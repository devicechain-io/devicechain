// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/connectorwire"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/devicechain-io/dc-microservice/webhooksig"
	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
	"github.com/devicechain-io/dc-outbound-connectors/model"
	"github.com/devicechain-io/dc-outbound-connectors/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type receiptTransport func(*http.Request) (*http.Response, error)

func (f receiptTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// lossCount records what the batcher reported lost, by reason.
type lossCount struct {
	mu sync.Mutex
	by map[string]int
}

func (l *lossCount) record(reason string, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.by == nil {
		l.by = map[string]int{}
	}
	l.by[reason] += n
}

func (l *lossCount) get(reason string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.by[reason]
}

// receiptExecutor is the publish test executor over a database that also holds the receipt
// table and the erasure fence, with the real batcher wired the way the service wires it.
func receiptExecutor(t *testing.T) (*Executor, *model.Api, *usagereceipt.Batcher, *lossCount, *gorm.DB) {
	t.Helper()
	e, api, _ := newPublishTestExecutor(t)
	db := api.RDB.Database
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1) // the batcher writes from its own goroutine into the same in-memory database
	require.NoError(t, rdb.RegisterTenantFence(db))
	systemDB := db.WithContext(core.WithSystemContext(context.Background()))
	require.NoError(t, systemDB.AutoMigrate(&rdb.PurgedTenant{}))
	require.NoError(t, schema.NewUsageConnectorReceiptsMigration().Migrate(systemDB))
	lost := &lossCount{}
	receipts := usagereceipt.NewBatcher(model.NewDispatchReceipts(api.RDB), lost.record, "connector dispatch")
	return e.WithReceipts(receipts), api, receipts, lost, systemDB
}

func receiptRows(t *testing.T, db *gorm.DB, tenant, key string) int {
	t.Helper()
	var n int
	require.NoError(t, db.Raw(`SELECT count(*) FROM tenant_usage_connector_receipts WHERE tenant_id = ? AND dispatch_key = ?`,
		tenant, key).Scan(&n).Error)
	return n
}

// requestFor builds a dispatch of kind against the seeded "pager" connector (publish) or a
// webhook URL the test transport answers (httpCall).
func requestFor(kind string) *connectorwire.ConnectorDispatchRequest {
	req := publishReq("pager")
	if kind == connectorwire.ConnectorKindHTTPCall {
		req.Kind, req.Publish = kind, nil
		req.HTTPCall = &connectorwire.HTTPCallDispatch{URL: "https://example.com"}
	}
	return req
}

// TestEachSendPathAdmitsOneReceiptPerLogicalDispatch pins the capture: both REACT send paths
// admit a receipt keyed by the dispatch's logical idempotency key, a redelivery of the same
// dispatch is still one receipt dated by its first write, and the receipt is admitted even when
// the destination fails (it records that the dispatch was handed to a sender, not its outcome).
func TestEachSendPathAdmitsOneReceiptPerLogicalDispatch(t *testing.T) {
	for _, kind := range []string{connectorwire.ConnectorKindHTTPCall, connectorwire.ConnectorKindPublish} {
		t.Run(kind, func(t *testing.T) {
			e, api, receipts, lost, db := receiptExecutor(t)
			ctx := core.WithTenant(context.Background(), "acme")
			seedMQTT(t, api, ctx, "pager", "")
			req := requestFor(kind)

			attempts := 0
			send := func() error {
				attempts++
				if attempts == 1 {
					return errors.New("temporary destination failure")
				}
				return nil
			}
			e.client.Transport = receiptTransport(func(*http.Request) (*http.Response, error) {
				if err := send(); err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
			})
			e.send = func(context.Context, connectorspec.Target, []byte, string) error { return send() }

			require.True(t, e.Execute(ctx, req).retryable)
			receipts.Flush(context.Background())
			require.Equal(t, 1, receiptRows(t, db, "acme", req.IdempotencyKey), "a failed send is still an admitted dispatch")

			require.NoError(t, db.Exec(`UPDATE tenant_usage_connector_receipts SET admitted_at = '2001-01-01'
				WHERE tenant_id = ? AND dispatch_key = ?`, "acme", req.IdempotencyKey).Error)
			require.Equal(t, outcomeSent, e.Execute(ctx, req).outcome)
			receipts.Flush(context.Background())
			require.Equal(t, 2, attempts)
			require.Equal(t, 1, receiptRows(t, db, "acme", req.IdempotencyKey), "a redelivery is the same logical dispatch")
			var day string
			require.NoError(t, db.Raw(`SELECT date(admitted_at) FROM tenant_usage_connector_receipts
				WHERE tenant_id = ? AND dispatch_key = ?`, "acme", req.IdempotencyKey).Scan(&day).Error)
			require.Equal(t, "2001-01-01", day, "the redelivery kept the first admission")
			require.Zero(t, lost.get(usagereceipt.LostWriteFailed))
		})
	}
}

func TestRedeliveryPreservesDestinationIdentity(t *testing.T) {
	for _, kind := range []string{connectorwire.ConnectorKindHTTPCall, connectorwire.ConnectorKindPublish} {
		t.Run(kind, func(t *testing.T) {
			e, api, receipts, _, db := receiptExecutor(t)
			req := requestFor(kind)
			attempts := 0
			send := func(body []byte, key string) error {
				attempts++
				require.Equal(t, req.IdempotencyKey, key, "attempt %d", attempts)
				require.Equal(t, []byte(req.Payload), body)
				if attempts == 1 {
					return errors.New("temporary destination failure")
				}
				return nil
			}
			if req.HTTPCall != nil {
				req.HTTPCall.SigningSecretRef = "hooks/prod"
				e.secrets = NewSecretResolver(signingStore(keyNew, ""))
				e.client.Transport = receiptTransport(func(r *http.Request) (*http.Response, error) {
					defer r.Body.Close()
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					require.Equal(t, req.IdempotencyKey, r.Header.Get(webhooksig.HeaderID))
					require.NoError(t, webhooksig.Verify(r.Header, body, time.Now(), 0, keyNew))
					if err := send(body, r.Header.Get("X-DC-Idempotency-Key")); err != nil {
						return nil, err
					}
					return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
				})
			} else {
				seedMQTT(t, api, core.WithTenant(context.Background(), "acme"), "pager", "")
				e.send = func(_ context.Context, _ connectorspec.Target, body []byte, key string) error {
					return send(body, key)
				}
			}
			dead, index := &fakeWriter{}, &fakeWriter{}
			c := NewDispatchConsumer(&fakeReader{}, dead, index, testProducer(), e, nil, time.Second, nil, 1,
				nil, core.NewReadPacer(nil, "test"))
			firstAck, retryAck := &countingAcker{}, &countingAcker{}
			first := withDispatchOrigin(wireMsg(t, dispatchSubject, 1, req, firstAck), 5)
			c.handle(context.Background(), first)
			require.Equal(t, 1, attempts)
			require.Zero(t, firstAck.n)
			receipts.Flush(context.Background())
			require.Equal(t, 1, receiptRows(t, db, req.Tenant, req.IdempotencyKey))

			c.handle(context.Background(), withDispatchOrigin(messaging.NewConsumedMessage(first.Subject, first.Value, 2, nil, retryAck), 5))
			require.Equal(t, 2, attempts)
			require.Equal(t, 1, retryAck.n)
			require.Empty(t, dead.written())
			require.Empty(t, index.written())
			receipts.Flush(context.Background())
			var count int
			require.NoError(t, db.Raw("SELECT count(*) FROM tenant_usage_connector_receipts").Scan(&count).Error)
			require.Equal(t, 1, count)
		})
	}
}

// TestAReceiptThatCannotBeWrittenNeverStopsADelivery is the contract that makes capture
// dormant: an unwritable receipt table and a tenant under the erasure fence each leave the
// delivery exactly as it was — sent, once — and the receipt is counted as lost by reason.
func TestAReceiptThatCannotBeWrittenNeverStopsADelivery(t *testing.T) {
	for _, kind := range []string{connectorwire.ConnectorKindHTTPCall, connectorwire.ConnectorKindPublish} {
		t.Run(kind, func(t *testing.T) {
			e, api, receipts, lost, db := receiptExecutor(t)
			ctx := core.WithTenant(context.Background(), "acme")
			seedMQTT(t, api, ctx, "pager", "")
			sends := 0
			e.client.Transport = receiptTransport(func(*http.Request) (*http.Response, error) {
				sends++
				return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
			})
			e.send = func(context.Context, connectorspec.Target, []byte, string) error { sends++; return nil }

			// The erasure fence refuses the write: delivered, counted as tenant_purged.
			now := time.Now().UTC()
			require.NoError(t, db.Create(&rdb.PurgedTenant{Token: "acme", Epoch: now, PlantedAt: now}).Error)
			res := e.Execute(ctx, requestFor(kind))
			require.Equal(t, outcomeSent, res.outcome, res.err)
			receipts.Flush(context.Background())
			require.Equal(t, 1, sends)
			require.Equal(t, 1, lost.get(usagereceipt.LostTenantPurged))
			require.Zero(t, lost.get(usagereceipt.LostWriteFailed), "the fence is not a database fault")
			require.NoError(t, db.Delete(&rdb.PurgedTenant{}, "token = ?", "acme").Error)

			// The table is gone: delivered, counted as write_failed.
			require.NoError(t, db.Migrator().DropTable("tenant_usage_connector_receipts"))
			req := requestFor(kind)
			req.IdempotencyKey = "idem-2"
			res = e.Execute(ctx, req)
			require.Equal(t, outcomeSent, res.outcome, res.err)
			receipts.Flush(context.Background())
			require.Equal(t, 2, sends)
			require.Equal(t, 1, lost.get(usagereceipt.LostWriteFailed))
		})
	}
}

// TestALocallyRefusedDispatchIsNotReceipted pins what a receipt counts: a send that was
// attempted. A destination the egress boundary refuses never left this service, so it is not
// a dispatch to bill.
func TestALocallyRefusedDispatchIsNotReceipted(t *testing.T) {
	e, api, receipts, _, db := receiptExecutor(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedMQTT(t, api, ctx, "pager", "")
	e.send = func(context.Context, connectorspec.Target, []byte, string) error { return egress.ErrBlocked }
	req := requestFor(connectorwire.ConnectorKindPublish)
	require.Equal(t, outcomeBlocked, e.Execute(ctx, req).outcome)
	receipts.Flush(context.Background())
	require.Zero(t, receiptRows(t, db, "acme", req.IdempotencyKey))
}

// slowStore is a receipt store whose every write takes far longer than any send here.
type slowStore struct{ delay time.Duration }

func (s slowStore) WriteReceipts(ctx context.Context, _ []string) error {
	select {
	case <-time.After(s.delay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TestASlowReceiptWriteDoesNotDelayADispatch pins that a dispatch never waits for its receipt:
// with every receipt write taking two seconds, a burst of dispatches is sent at the speed of
// the sender alone.
func TestASlowReceiptWriteDoesNotDelayADispatch(t *testing.T) {
	e, api, _, _, _ := receiptExecutor(t)
	slow := usagereceipt.NewBatcher(slowStore{delay: 2 * time.Second}, nil, "connector dispatch")
	slow.SetLinger(time.Millisecond)
	e.WithReceipts(slow)
	ctx := core.WithTenant(context.Background(), "acme")
	seedMQTT(t, api, ctx, "pager", "")
	e.send = func(context.Context, connectorspec.Target, []byte, string) error { return nil }
	start := time.Now()
	for i := range 20 {
		req := requestFor(connectorwire.ConnectorKindPublish)
		req.IdempotencyKey = fmt.Sprintf("idem-%d", i)
		require.Equal(t, outcomeSent, e.Execute(ctx, req).outcome)
		time.Sleep(2 * time.Millisecond) // let the linger start a write that then hangs
	}
	require.Less(t, time.Since(start), time.Second, "dispatches waited on a slow receipt write")
	drain, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	slow.Flush(drain)
}
