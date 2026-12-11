// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/connectorwire"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
	"github.com/stretchr/testify/require"
)

type receiptTransport func(*http.Request) (*http.Response, error)

func (f receiptTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestConnectorReceiptAtBothSendBoundaries(t *testing.T) {
	for _, kind := range []string{connectorwire.ConnectorKindHTTPCall, connectorwire.ConnectorKindPublish} {
		t.Run(kind, func(t *testing.T) {
			e, api, _ := newPublishTestExecutor(t)
			ctx := core.WithTenant(context.Background(), "acme")
			db := api.RDB.DB(core.WithSystemContext(context.Background()))
			seedMQTT(t, api, ctx, "pager", "")
			req := publishReq("pager")
			if kind == connectorwire.ConnectorKindHTTPCall {
				req.Kind, req.Publish = kind, nil
				req.HTTPCall = &connectorwire.HTTPCallDispatch{URL: "https://example.com"}
			}
			count := func() int {
				t.Helper()
				var rows int
				require.NoError(t, db.Raw(`SELECT count(*) FROM tenant_usage_connector_receipts
					WHERE tenant_id = ? AND dispatch_key = ? AND date(admitted_at) = CURRENT_DATE`,
					req.Tenant, req.IdempotencyKey).Scan(&rows).Error, "receipt must already exist at the send boundary")
				return rows
			}
			admittedAt := func() string {
				t.Helper()
				var stamp string
				require.NoError(t, db.Raw(`SELECT date(admitted_at) FROM tenant_usage_connector_receipts
					WHERE tenant_id = ? AND dispatch_key = ?`, req.Tenant, req.IdempotencyKey).Scan(&stamp).Error)
				return stamp
			}
			attempts := 0
			send := func() error {
				attempts++
				if attempts == 1 {
					require.Equal(t, 1, count(), "one receipt under the logical dispatch key")
					return errors.New("temporary destination failure")
				}
				require.Equal(t, "2001-01-01", admittedAt(), "retry kept the first admission day")
				return nil
			}
			e.client.Transport = receiptTransport(func(*http.Request) (*http.Response, error) {
				if err := send(); err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: http.StatusNoContent}, nil
			})
			e.send = func(context.Context, connectorspec.Target, []byte, string) error { return send() }

			require.True(t, e.Execute(ctx, req).retryable)
			require.NoError(t, db.Exec(`UPDATE tenant_usage_connector_receipts SET admitted_at = '2001-01-01'
				WHERE tenant_id = ? AND dispatch_key = ?`, req.Tenant, req.IdempotencyKey).Error)
			require.Equal(t, outcomeSent, e.Execute(ctx, req).outcome, "duplicate receipt must allow delivery retry")
			require.Equal(t, 2, attempts)
			require.Equal(t, "2001-01-01", admittedAt())

			now := time.Now().UTC()
			require.NoError(t, db.Create(&rdb.PurgedTenant{Token: req.Tenant, Epoch: now, PlantedAt: now}).Error)
			require.ErrorIs(t, e.Execute(ctx, req).err, rdb.ErrTenantPurged, "fence also applies to duplicate keys")
			require.Equal(t, 2, attempts)
			require.NoError(t, db.Delete(&rdb.PurgedTenant{}, "token = ?", req.Tenant).Error)

			require.NoError(t, db.Migrator().DropTable("tenant_usage_connector_receipts"))
			failed := e.Execute(ctx, req)
			require.True(t, failed.retryable)
			require.ErrorContains(t, failed.err, "receipt")
			require.Equal(t, 2, attempts, "an unwritable receipt must leave the send unstarted")
		})
	}
}

func TestDispatchReceiptFenceSettlesWithoutDeadLetter(t *testing.T) {
	e, api, _ := newPublishTestExecutor(t)
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	now := time.Now().UTC()
	require.NoError(t, db.Create(&rdb.PurgedTenant{Token: "acme", Epoch: now, PlantedAt: now}).Error)
	srv, hits := countingServer(t)
	dead := &fakeWriter{}
	c := NewDispatchConsumer(&fakeReader{}, dead, nil, testProducer(), e, nil, time.Second, nil,
		1, nil, core.NewReadPacer(nil, "test"))
	req := &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme", IdempotencyKey: "idem",
		HTTPCall: &connectorwire.HTTPCallDispatch{URL: srv.URL},
	}
	ack := &fakeAck{}
	c.handle(context.Background(), wireMsg(t, dispatchSubject, 1, req, ack))
	require.True(t, ack.acked)
	require.Empty(t, dead.messages)
	require.Zero(t, hits.Load())
}
