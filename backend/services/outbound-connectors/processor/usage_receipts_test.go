// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/connectorwire"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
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
func receiptExecutor(t *testing.T) (*Executor, *model.Api, *DispatchReceipts, *lossCount, *gorm.DB) {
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
	receipts := NewDispatchReceipts(api, lost.record)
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
			require.Zero(t, lost.get(receiptLostWriteFailed))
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
			require.Equal(t, 1, lost.get(receiptLostTenantPurged))
			require.Zero(t, lost.get(receiptLostWriteFailed), "the fence is not a database fault")
			require.NoError(t, db.Delete(&rdb.PurgedTenant{}, "token = ?", "acme").Error)

			// The table is gone: delivered, counted as write_failed.
			require.NoError(t, db.Migrator().DropTable("tenant_usage_connector_receipts"))
			req := requestFor(kind)
			req.IdempotencyKey = "idem-2"
			res = e.Execute(ctx, req)
			require.Equal(t, outcomeSent, res.outcome, res.err)
			receipts.Flush(context.Background())
			require.Equal(t, 2, sends)
			require.Equal(t, 1, lost.get(receiptLostWriteFailed))
		})
	}
}

// blockingStore holds every write until released, counting the calls by tenant.
type blockingStore struct {
	release chan struct{}
	mu      sync.Mutex
	calls   map[string][]int
	started chan struct{}
}

func newBlockingStore() *blockingStore {
	return &blockingStore{release: make(chan struct{}), calls: map[string][]int{}, started: make(chan struct{}, 64)}
}

func (s *blockingStore) RecordDispatchReceipts(ctx context.Context, keys []string) error {
	tenant, _ := core.TenantFromContext(ctx)
	s.mu.Lock()
	s.calls[tenant] = append(s.calls[tenant], len(keys))
	s.mu.Unlock()
	s.started <- struct{}{}
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TestAdmitDoesNotWaitForTheDatabase pins that the receipt write is off the send path: with
// the store hung, a full batch still returns from Admit at once, the batch is written as one
// statement group per tenant, and what piles up beyond the bound is dropped and counted rather
// than held.
func TestAdmitDoesNotWaitForTheDatabase(t *testing.T) {
	store := newBlockingStore()
	lost := &lossCount{}
	r := NewDispatchReceipts(store, lost.record)

	start := time.Now()
	for i := range receiptBatchMax {
		tenant := "a"
		if i%2 == 1 {
			tenant = "b"
		}
		r.Admit(tenant, "k"+strconv.Itoa(i))
	}
	<-store.started // the full batch started a write, which is now hung
	for i := range receiptPendingMax + 1 {
		r.Admit("a", "more-"+strconv.Itoa(i))
	}
	require.Less(t, time.Since(start), 2*time.Second, "Admit must never wait on the store")
	require.Equal(t, 1, lost.get(receiptLostQueueFull), "beyond the bound one receipt is dropped and counted")

	close(store.release)
	r.Flush(context.Background())
	store.mu.Lock()
	defer store.mu.Unlock()
	require.Equal(t, receiptBatchMax/2, store.calls["b"][0], "one write per tenant per batch")
	total := 0
	for _, calls := range store.calls {
		for _, n := range calls {
			total += n
		}
	}
	require.Equal(t, receiptBatchMax+receiptPendingMax, total, "every admitted receipt within the bound was written")
}

// TestALingeringReceiptIsWrittenWithoutAFullBatch pins the linger: a lone receipt is written
// on the timer, not held until a batch fills or the service stops.
func TestALingeringReceiptIsWrittenWithoutAFullBatch(t *testing.T) {
	store := newBlockingStore()
	close(store.release)
	r := NewDispatchReceipts(store, nil)
	r.linger = 10 * time.Millisecond
	r.Admit("a", "k1")
	r.Admit("a", "k1") // the same logical dispatch is admitted once
	select {
	case <-store.started:
	case <-time.After(5 * time.Second):
		t.Fatal("a lone receipt was never written")
	}
	r.Flush(context.Background())
	store.mu.Lock()
	defer store.mu.Unlock()
	require.Equal(t, []int{1}, store.calls["a"])
}

// TestANilBatcherCapturesNothing pins that an executor without receipts sends as before.
func TestANilBatcherCapturesNothing(t *testing.T) {
	var r *DispatchReceipts
	r.Admit("a", "k")
	r.Flush(context.Background())
}
