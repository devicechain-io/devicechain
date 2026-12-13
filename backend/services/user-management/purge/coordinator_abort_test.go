// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package purge

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The coordinator asks for store names when checking the registry and again
// when it reaches each store. Switch owners only after the first store ran.
type handoffBroker struct {
	*Broker
	first *fakeStore
	reuse func()
}

func (b *handoffBroker) Name() string {
	if b.first.calls > 0 && b.reuse != nil {
		b.reuse()
		b.reuse = nil
	}
	return b.Broker.Name()
}

func TestStalePurgePassCannotEraseSuccessorBrokerMessages(t *testing.T) {
	ctx := context.Background()
	nc := kvRig(t)
	js, err := nc.JetStream()
	require.NoError(t, err)
	stream := messaging.StreamName("inst1", streams.InboundEvents)
	subject := messaging.ScopedSubject("inst1", "acme", streams.InboundEvents)
	_, err = js.AddStream(&nats.StreamConfig{Name: stream, Subjects: []string{messaging.StreamSubject("inst1", streams.InboundEvents)}})
	require.NoError(t, err)
	_, err = js.Publish(subject, []byte("predecessor"))
	require.NoError(t, err)

	broker := NewBroker(kvConn{nc}, "inst1", nil)
	h := newHarness(t, &fakeStore{name: StoreRelational}, broker)
	tenant := h.deleteTenant("acme")
	epoch := *tenant.PurgeEpoch
	require.NoError(t, h.passResult())
	require.EqualValues(t, 1, h.ledger("acme", epoch)[StoreBroker].Rows)
	h.clock = h.clock.Add(time.Hour)

	// Simulate losing the advisory session just after the first store commits.
	// Run the peer synchronously so the stale pass resumes only after token reuse.
	peer := NewCoordinator(&core.Microservice{FunctionalArea: "user-management"}, h.iam, h.coord.db,
		[]Store{&fakeStore{name: StoreRelational}, broker}, time.Minute, settleWindow, tokenHoldWindow, core.NewNoOpLifecycleCallbacks())
	peer.now = h.coord.now
	successor := &iam.Tenant{Token: "acme"}
	var published *nats.PubAck
	var completed *iam.TenantPurge
	var ledger map[string]iam.TenantPurgeStore
	first := &fakeStore{name: StoreRelational}
	h.coord.stores = []Store{first, &handoffBroker{Broker: broker, first: first, reuse: func() {
		require.NoError(t, peer.PurgeTenant(ctx, tenant))
		completed = erasureRecord(t, h, "acme", epoch)
		require.NotNil(t, completed.CompletedAt)
		ledger = h.ledger("acme", epoch)
		require.NoError(t, h.iam.CreateTenant(ctx, successor))
		published, err = js.Publish(subject, []byte("successor"))
		require.NoError(t, err)
	}}}

	staleErr := h.coord.PurgeTenant(ctx, tenant)
	require.NotNil(t, published)
	msg, err := js.GetMsg(stream, published.Sequence)
	require.NoError(t, err, "a stale pass erased the successor's message")
	require.Equal(t, "successor", string(msg.Data))
	require.Error(t, staleErr)
	live, err := h.iam.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, successor.ID, live.ID)
	require.Equal(t, iam.PurgeActive, live.PurgeState)
	require.Equal(t, completed, erasureRecord(t, h, "acme", epoch))
	require.Equal(t, ledger, h.ledger("acme", epoch))
}

func TestFailedLedgerWriteAfterLateRowsRestartsBothWindows(t *testing.T) {
	store := &reappearingStore{name: StoreTelemetry, rowsOnCall: map[int]int64{3: 42}}
	h := newHarness(t, store)
	h.coord.tokenHold = erasedHold
	epoch := *h.deleteTenant("acme").PurgeEpoch
	require.NoError(t, h.passResult())
	h.clock = h.clock.Add(settleWindow)
	require.NoError(t, h.passResult())
	require.NotNil(t, erasureRecord(t, h, "acme", epoch).ErasedAt)

	// Lose the result after the late rows have actually been erased.
	failed := false
	require.NoError(t, h.coord.db.Database.Callback().Create().Before("gorm:create").
		Register("test:lose_result", func(tx *gorm.DB) {
			line, ok := tx.Statement.Dest.(*iam.TenantPurgeStore)
			if ok && line.Rows == 42 && !failed {
				failed = true
				tx.AddError(errors.New("ledger unavailable"))
			}
		}))
	h.clock = h.clock.Add(erasedHold + MintSlack)
	require.Error(t, h.passResult())
	require.True(t, failed)
	require.Nil(t, erasureRecord(t, h, "acme", epoch).ErasedAt)

	h.clock = h.clock.Add(time.Minute)
	require.NoError(t, h.passResult())
	require.True(t, h.exists("acme"), "an empty retry cannot inherit the pre-failure windows")
	rec := erasureRecord(t, h, "acme", epoch)
	require.Nil(t, rec.CompletedAt)
	require.Nil(t, rec.ErasedAt)
	since := h.ledger("acme", epoch)[store.name].CleanSince
	require.NotNil(t, since)
	require.True(t, since.Equal(h.clock))

	h.clock = since.Add(settleWindow)
	require.NoError(t, h.passResult())
	require.NotNil(t, erasureRecord(t, h, "acme", epoch).ErasedAt)
	h.clock = since.Add(erasedHold + MintSlack - time.Second)
	require.NoError(t, h.passResult())
	require.True(t, h.exists("acme"))
	h.clock = h.clock.Add(time.Second)
	require.NoError(t, h.passResult())
	require.False(t, h.exists("acme"))
	require.NotNil(t, erasureRecord(t, h, "acme", epoch).CompletedAt)
}
