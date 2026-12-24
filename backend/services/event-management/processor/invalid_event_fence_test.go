// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// drainFailed publishes every report OnInvalidEvent queued, without blocking on an empty
// channel, and returns how many there were.
func drainFailed(eproc *EventPersistenceProcessor) int {
	n := 0
	for len(eproc.failed) > 0 {
		eproc.ProcessFailedEvent(context.Background())
		n++
	}
	return n
}

// An unreadable message is reported on the failed-events stream with its bytes, which that
// stream keeps for its retention. For a tenant whose data this area has erased that report
// would be a copy of the tenant's bytes made after the purge, so the erasure fence is read
// first, as every write is: a fenced tenant's unreadable message is acked and nothing is
// published. When the fence cannot be read the refusal is still reported, without its bytes,
// and the live events beside it are stored as before. A processor with no fence read keeps no
// bytes either. An unfenced tenant is the control: its report keeps the bytes.
func TestAnErasedTenantsUnreadableEventIsNotArchived(t *testing.T) {
	outage := errors.New("connection refused")
	for _, tc := range []struct {
		name    string
		fenced  bool
		fence   func(r *batchRig) func(context.Context, string) error
		reports int
		payload bool
	}{
		{name: "erased tenant", fenced: true, reports: 0},
		{name: "unerased tenant (control)", reports: 1, payload: true},
		{name: "fence unreadable", reports: 1, fence: func(*batchRig) func(context.Context, string) error {
			return func(context.Context, string) error { return outage }
		}},
		{name: "no fence read configured", reports: 1, fence: func(*batchRig) func(context.Context, string) error { return nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBatchRig(t, 16)
			eproc, writer := newFailedEventProcessor(t)
			r.ep.Invalid = eproc.OnInvalidEvent
			// The service's own read (rdb.CheckTenantFence), on the rig's fenced database.
			eproc.invalidFence = func(ctx context.Context, tenant string) error {
				return rdb.CheckTenantFence(ctx, r.db, tenant)
			}
			if tc.fence != nil {
				eproc.invalidFence = tc.fence(r)
			}
			if tc.fenced {
				now := time.Now().UTC()
				require.NoError(t, sysDB(r.db).Create(&rdb.PurgedTenant{Token: fenceCostTenant, Epoch: now, PlantedAt: now}).Error)
			}

			bad := envelopeOf(t, r.acks, 0, fenceCostTenant, 5, 1, envelopeEvents(2)...)
			bad.Value = bad.Value[:len(bad.Value)/2] // truncated: unreadable
			original := append([]byte(nil), bad.Value...)
			live := envelopeOf(t, r.acks, 1, fenceCostTenant, 6, 1, envelopeEvents(2)...)
			r.run([]messaging.Message{bad, live})

			require.Equal(t, tc.reports, drainFailed(eproc))
			require.Equal(t, 1, r.acks.acked()[0], "the unreadable message is settled once, terminally")
			if !tc.fenced {
				require.Equal(t, 1, r.acks.acked()[1], "the live message beside it is acked")
				require.EqualValues(t, 2, tenantEvents(t, r.db, fenceCostTenant), "the live events are stored")
			}
			require.Len(t, writer.messages, tc.reports, "reports published")
			if tc.reports == 0 {
				return
			}
			var pf resolvedevent.PFailedEvent
			require.NoError(t, proto.Unmarshal(writer.messages[0].Value, &pf))
			require.EqualValues(t, resolvedevent.FailureReason_Invalid, pf.Reason)
			require.Equal(t, []string{fenceCostTenant}, writer.tenants)
			if tc.payload {
				require.Equal(t, original, pf.Payload, "an unerased tenant's unreadable message keeps its bytes")
				return
			}
			require.Empty(t, pf.Payload, "bytes were archived without a fence read that cleared them")
			require.Contains(t, pf.Message, "payload not retained")
			rec, err := ParseFailedRecord(writer.messages[0].Value)
			require.NoError(t, err)
			require.False(t, rec.PayloadRetained)
		})
	}
}

// The fence read is bounded: a database that does not answer stalls the writer that met the
// unreadable message for invalidFenceTimeout at most, and the report is then made without
// its payload.
func TestTheInvalidEventFenceReadIsBounded(t *testing.T) {
	eproc, writer := newFailedEventProcessor(t)
	eproc.invalidFence = func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		eproc.OnInvalidEvent(errors.New("unreadable"), messaging.Message{Subject: "inst.tenant1.resolved-events", Value: []byte("bytes")}, func(error) {})
	}()
	select {
	case <-returned:
	case <-time.After(invalidFenceTimeout + 2*time.Second):
		t.Fatal("the fence read is not bounded: the writer is still waiting on it")
	}
	require.Equal(t, 1, drainFailed(eproc))
	var pf resolvedevent.PFailedEvent
	require.NoError(t, proto.Unmarshal(writer.messages[0].Value, &pf))
	require.Empty(t, pf.Payload)
}
