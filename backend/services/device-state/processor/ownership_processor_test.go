// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"math"
	"sync/atomic"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	dmproto "github.com/devicechain-io/dc-device-management/proto"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/storehold/holdtest"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type factAck struct {
	acked int
	delay time.Duration
}

func (a *factAck) Ack() error { a.acked++; return nil }

func (a *factAck) NakWithDelay(delay time.Duration) error {
	a.delay = delay
	return nil
}

func TestAffinityNonOwnerDefersOwnershipFact(t *testing.T) {
	api := &recordingApplier{err: model.ErrAffinityBucketUnowned}
	ack := &factAck{}
	msg := factMessage(t, "instance1.acme-tenant.device-ownership", messaging.MaxDeliver, ack)
	(&OwnershipProcessor{Api: api}).handle(t.Context(), msg)
	require.Zero(t, ack.acked)
	require.Positive(t, ack.delay)
}

// recordingApplier records what the consumer asked of the projection, under which context.
type recordingApplier struct {
	calls       int
	tenant      string
	scoped      bool
	claims      bool
	device      string
	anchors     []string
	incarnation uint64
	changed     time.Time
	err         error
}

func (r *recordingApplier) ApplyDeviceOwnership(ctx context.Context, device string, anchors []string, changed time.Time, incarnation uint64) (bool, error) {
	r.calls++
	r.incarnation = incarnation
	r.tenant, _ = core.TenantFromContext(ctx)
	_, r.scoped = auth.ScopeFromContext(ctx)
	_, r.claims = auth.ClaimsFromContext(ctx)
	r.device, r.anchors, r.changed = device, anchors, changed
	return r.err == nil, r.err
}

func factMessage(t *testing.T, subject string, delivered int, ack *factAck) messaging.Message {
	t.Helper()
	b, err := dmproto.MarshalDeviceOwnershipChangedEvent(&dmcontract.DeviceOwnershipChangedEvent{DeviceToken: "pump-1", DeviceIncarnation: 23,
		Anchors: []string{"customer:globex", "area:north"}, ChangedTime: time.Date(2026, 10, 16, 9, 1, 0, 0, time.UTC)})
	require.NoError(t, err)
	return messaging.NewConsumedMessage(subject, b, delivered, nil, ack)
}

// A fact is applied under the TENANT OF ITS SUBJECT and nothing else — no caller's claims,
// so no scope — with exactly the device, owners and change time it carries, and acked.
func TestAnOwnershipFactIsAppliedAsTheProjectionsOwnWrite(t *testing.T) {
	api := &recordingApplier{}
	ack := &factAck{}
	(&OwnershipProcessor{Api: api}).handle(context.Background(), factMessage(t, "instance1.acme-tenant.device-ownership", 1, ack))
	require.Equal(t, 1, api.calls)
	require.Equal(t, "acme-tenant", api.tenant)
	require.False(t, api.scoped, "the consumer's write must not be bounded by anybody's scope")
	require.False(t, api.claims, "the consumer's write must carry no caller")
	require.Equal(t, "pump-1", api.device)
	require.Equal(t, uint64(23), api.incarnation)
	require.Equal(t, []string{"customer:globex", "area:north"}, api.anchors)
	require.True(t, api.changed.Equal(time.Date(2026, 10, 16, 9, 1, 0, 0, time.UTC)))
	require.Equal(t, 1, ack.acked)
}

// A fact no redelivery can fix is acked and dropped without a write; a failed write takes the
// platform's disposition — left for redelivery, then for advisory recovery, and
// settled at once for an erased tenant.
func TestOwnershipFactDispositions(t *testing.T) {
	cases := []struct {
		name      string
		subject   string
		payload   []byte
		delivered int
		err       error
		wantCalls int
		wantAcked int
	}{
		{name: "no tenant in the subject", subject: "nonsense", delivered: 1, wantCalls: 0, wantAcked: 1},
		{name: "a payload that will not decode", subject: "instance1.t.device-ownership", payload: []byte{0xff, 0x01},
			delivered: 1, wantCalls: 0, wantAcked: 1},
		{name: "a transient failure is left for redelivery", subject: "instance1.t.device-ownership", delivered: 1,
			err: errors.New("connection refused"), wantCalls: 1, wantAcked: 0},
		{name: "the last delivery leaves recovery to the recorder", subject: "instance1.t.device-ownership", delivered: messaging.MaxDeliver,
			err: errors.New("connection refused"), wantCalls: 1, wantAcked: 0},
		{name: "an erased tenant is settled", subject: "instance1.t.device-ownership", delivered: 1,
			err: fmt.Errorf("write: %w", rdb.ErrTenantPurged), wantCalls: 1, wantAcked: 1},
		{name: "an incarnation above bigint is dropped", subject: "instance1.t.device-ownership", payload: oversizedFact(t),
			delivered: 1, wantCalls: 0, wantAcked: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := &recordingApplier{err: c.err}
			ack := &factAck{}
			msg := factMessage(t, c.subject, c.delivered, ack)
			if c.payload != nil {
				msg = messaging.NewConsumedMessage(c.subject, c.payload, c.delivered, nil, ack)
			}
			(&OwnershipProcessor{Api: api}).handle(context.Background(), msg)
			require.Equal(t, c.wantCalls, api.calls)
			require.Equal(t, c.wantAcked, ack.acked)
		})
	}
}

// ownersOf reads the event's anchors in the form a scope names, keeps an empty set as a
// stamp of its own, drops an anchor missing either half, and takes the event's RECEIPT time
// as the stamp's precedence — never its occurred time, which the device chose.
func TestAResolvedEventCarriesItsOwnersStamp(t *testing.T) {
	occurred := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	received := time.Date(2026, 10, 16, 9, 0, 0, 0, time.UTC)
	got := ownersOf(&resolvedevent.ResolvedEvent{OccurredTime: occurred, ProcessedTime: received, Anchors: []resolvedevent.ResolvedAnchor{
		{AnchorType: "customer", AnchorToken: "acme"}, {AnchorType: "area", AnchorToken: "north"},
		{AnchorType: "", AnchorToken: "orphan"}, {AnchorType: "customer", AnchorToken: ""},
	}})
	require.Equal(t, []string{"customer:acme", "area:north"}, got.Anchors)
	require.True(t, got.At.Equal(received), "precedence is the receipt time, got %v", got.At)

	none := ownersOf(&resolvedevent.ResolvedEvent{OccurredTime: occurred, ProcessedTime: received})
	require.NotNil(t, none.Anchors, "owned by nobody is a stamp, not an absent one")
	require.Empty(t, none.Anchors)
	require.True(t, none.At.Equal(received))
}

// outageApplier refuses ApplyDeviceOwnership with err for the first `failures` calls.
type outageApplier struct {
	failures int32
	err      error
	calls    atomic.Int32
}

func (o *outageApplier) ApplyDeviceOwnership(context.Context, string, []string, time.Time, uint64) (bool, error) {
	if o.calls.Add(1) <= o.failures {
		return false, o.err
	}
	return true, nil
}

func holdFor(store *holdtest.Store) *storehold.Holder {
	return &storehold.Holder{Name: "test", Probe: store.Probe, Tune: holdtest.FastTuning()}
}

func finishes(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not finish", what)
	}
}

// 🔴 A DROPPED OWNERSHIP FACT DOES NOT REPAIR ITSELF for a device that was sold and reports
// nothing: it stays in its old owner's scoped view. On its LAST delivery, with the database
// refusing writes, the fact is held and applied once the store answers. The control (no hold)
// leaves it unacked; a poison fact (connection error, live store) still takes its budget.
func TestAnOwnershipFactIsHeldThroughAStoreOutage(t *testing.T) {
	for _, tc := range []struct {
		name    string
		hold    bool
		err     error
		applied bool
	}{
		{"store down, held", true, holdtest.DiskFull, true},
		{"control: no hold", false, holdtest.DiskFull, false},
		{"poison, store answers", true, holdtest.ConnLost, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &outageApplier{failures: 3, err: tc.err}
			if tc.hold && !tc.applied {
				api.failures = 1 << 30
			}
			op := &OwnershipProcessor{Api: api}
			if tc.hold {
				op.Hold = holdFor(&holdtest.Store{})
			}
			ack := &factAck{}
			finishes(t, "handle", func() {
				op.handle(context.Background(), factMessage(t, "instance1.acme.device-ownership", messaging.MaxDeliver, ack))
			})
			if tc.applied {
				require.Equal(t, 1, ack.acked)
				require.Equal(t, int32(4), api.calls.Load(), "three refusals, then applied")
				return
			}
			require.Zero(t, ack.acked)
			if tc.hold {
				require.Equal(t, int32(1), api.calls.Load(), "a poison fact is not re-run")
			}
		})
	}
}

// Shutdown during a hold leaves the fact unacked even on its last delivery.
func TestAHeldOwnershipFactIsLeftUnackedOnShutdown(t *testing.T) {
	api := &outageApplier{failures: 1 << 30, err: holdtest.DiskFull}
	ctx, cancel := context.WithCancel(context.Background())
	op := &OwnershipProcessor{Api: api, Hold: holdFor(&holdtest.Store{}), procCtx: ctx}
	ack := &factAck{}
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	finishes(t, "a held fact on shutdown", func() {
		op.handle(ctx, factMessage(t, "instance1.acme.device-ownership", messaging.MaxDeliver, ack))
	})
	require.Zero(t, ack.acked)
}

// oversizedFact carries an incarnation the projection refuses on every delivery.
func oversizedFact(t *testing.T) []byte {
	t.Helper()
	b, err := dmproto.MarshalDeviceOwnershipChangedEvent(&dmcontract.DeviceOwnershipChangedEvent{DeviceToken: "pump-1",
		DeviceIncarnation: math.MaxInt64 + 1, ChangedTime: time.Date(2026, 10, 16, 9, 1, 0, 0, time.UTC)})
	require.NoError(t, err)
	return b
}

func abandonedFact(t *testing.T) messaging.MaxDelivery {
	t.Helper()
	msg := factMessage(t, "instance1.acme.device-ownership", messaging.MaxDeliver, &factAck{})
	return messaging.MaxDelivery{
		Suffix:   streams.DeviceOwnership,
		Original: &nats.RawStreamMsg{Subject: msg.Subject, Data: msg.Value},
	}
}

func TestDelayedOwnershipCannotReplaceSmallerLiveIncarnation(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceState{}, &model.PendingOwnership{}, &model.LatestMeasurement{}, &model.LatestMeasurementText{}, &model.LatestLocation{}, &model.DroppedMeasurement{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC().Truncate(time.Millisecond)
	u := raceUpdate("d", 17, at, 17)
	u.Identity.Owners = model.Owners{Anchors: []string{"customer:live"}, At: at}
	require.NoError(t, api.MergeProjectionEvent(ctx, u))
	assertDelayedOwnershipIgnored(t, api, ctx, 23, at.Add(-time.Minute))
}

func TestDelayedOwnershipRecoveryAfterTransfer(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceState{}, &model.PendingOwnership{}, &model.LatestMeasurement{}, &model.LatestMeasurementText{}, &model.LatestLocation{}, &model.DroppedMeasurement{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	assertRecoveredTransfer(t, api)
}

func assertRecoveredTransfer(t *testing.T, api *model.Api) {
	t.Helper()
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	require.NoError(t, api.MergeProjectionEvent(ctx, raceUpdate("d", 17, at, 17)))
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:live"}, at.Add(time.Minute), 17)
	require.NoError(t, err)
	require.True(t, applied)
	assertDelayedOwnershipIgnored(t, api, ctx, 17, at)
}

func assertDelayedOwnershipIgnored(t *testing.T, api *model.Api, ctx context.Context, deleted uint64, at time.Time) {
	t.Helper()
	snapshot := func() []any {
		t.Helper()
		rows := []any{&model.DeviceState{}, &model.LatestMeasurement{}, &model.LatestLocation{}, &model.DroppedMeasurement{}}
		for _, row := range rows {
			require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", "d").First(row).Error)
		}
		return rows
	}
	before := snapshot()
	anchors := []string{"customer:deleted"}
	applied, err := api.ApplyDeviceOwnership(ctx, "d", anchors, at, deleted)
	require.NoError(t, err)
	require.False(t, applied)
	require.Equal(t, before, snapshot())

	d := abandonedFact(t)
	d.Original.Subject = "instance1.a.device-ownership"
	d.Original.Data, err = dmproto.MarshalDeviceOwnershipChangedEvent(&dmcontract.DeviceOwnershipChangedEvent{
		DeviceToken: "d", DeviceIncarnation: deleted, Anchors: anchors, ChangedTime: at,
	})
	require.NoError(t, err)
	op := &OwnershipProcessor{Microservice: &core.Microservice{InstanceId: "instance1"}, Api: api, Hold: holdFor(&holdtest.Store{})}
	recoverFact := op.RecoverDeliveries(func(context.Context, messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
		return messaging.MaxDeliveryLettered, nil
	})
	outcome, err := recoverFact(t.Context(), d)
	require.NoError(t, err)
	require.Equal(t, messaging.MaxDeliveryLettered, outcome)
	require.Equal(t, before, snapshot())
}

func TestOwnershipRecovery(t *testing.T) {
	transient := errors.New("write failed")
	for _, tc := range []struct {
		name       string
		outcome    messaging.MaxDeliveryOutcome
		recordErr  error
		applyErr   error
		final      bool
		change     func(*messaging.MaxDelivery)
		wantWrites int
		wantErr    error
	}{
		{name: "lettered", outcome: messaging.MaxDeliveryLettered, wantWrites: 1},
		{name: "letter lost", outcome: messaging.MaxDeliveryLost, final: true, wantWrites: 1},
		{name: "recorder retry", recordErr: transient, wantErr: transient},
		{name: "deleted", outcome: messaging.MaxDeliveryTenantDeleted},
		{name: "unattributable", outcome: messaging.MaxDeliveryUnattributable},
		{name: "retry", outcome: messaging.MaxDeliveryLettered, applyErr: transient, wantWrites: 1, wantErr: transient},
		{name: "final", outcome: messaging.MaxDeliveryLettered, final: true, applyErr: transient, wantWrites: 1, wantErr: transient},
		{name: "lost and failed", outcome: messaging.MaxDeliveryLost, final: true, applyErr: transient, wantWrites: 1, wantErr: transient},
		{name: "purged during write", outcome: messaging.MaxDeliveryLettered, applyErr: fmt.Errorf("write: %w", rdb.ErrTenantPurged), wantWrites: 1},
		{name: "other stream", outcome: messaging.MaxDeliveryLettered, change: func(d *messaging.MaxDelivery) { d.Suffix = streams.EntityDeleted }},
		{name: "other instance", outcome: messaging.MaxDeliveryLettered, change: func(d *messaging.MaxDelivery) { d.Original.Subject = "other.acme.device-ownership" }},
		{name: "other subject", outcome: messaging.MaxDeliveryLettered, change: func(d *messaging.MaxDelivery) { d.Original.Subject += ".extra" }},
		{name: "malformed", outcome: messaging.MaxDeliveryLettered, change: func(d *messaging.MaxDelivery) { d.Original.Data = []byte{0xff} }},
		{name: "incarnation above bigint", outcome: messaging.MaxDeliveryLettered, final: true, applyErr: transient,
			change: func(d *messaging.MaxDelivery) { d.Original.Data = oversizedFact(t) }},
		{name: "missing", outcome: messaging.MaxDeliveryGone, change: func(d *messaging.MaxDelivery) { d.Original = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := abandonedFact(t)
			d.Final = tc.final
			if tc.change != nil {
				tc.change(&d)
			}
			api := &recordingApplier{err: tc.applyErr}
			op := &OwnershipProcessor{Microservice: &core.Microservice{InstanceId: "instance1"}, Api: api, Hold: holdFor(&holdtest.Store{})}
			records := 0
			recoverFact := op.RecoverDeliveries(func(_ context.Context, got messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
				records++
				require.Equal(t, d, got)
				require.Zero(t, api.calls)
				return tc.outcome, tc.recordErr
			})
			outcome, err := recoverFact(t.Context(), d)
			require.Equal(t, 1, records)
			require.Equal(t, tc.wantWrites, api.calls)
			if api.calls > 0 {
				require.Equal(t, "acme", api.tenant)
				require.Equal(t, "pump-1", api.device)
				require.Equal(t, uint64(23), api.incarnation)
				require.Equal(t, []string{"customer:globex", "area:north"}, api.anchors)
				require.Equal(t, time.Date(2026, 10, 16, 9, 1, 0, 0, time.UTC), api.changed)
			}
			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantErr != nil {
				require.Empty(t, outcome)
			} else {
				require.Equal(t, tc.outcome, outcome)
			}
		})
	}
}

func TestOwnershipRecoveryHoldsFinalAdvisory(t *testing.T) {
	d := abandonedFact(t)
	d.Final = true
	advisory, ack := holdtest.Msg("advisory", nil, messaging.MaxDeliver)
	d.Advisory = advisory
	api := &outageApplier{failures: 2, err: holdtest.DiskFull}
	stopped, stop := context.WithCancel(t.Context())
	stop() // The ownership reader may already have stopped before the recorder.
	op := &OwnershipProcessor{Microservice: &core.Microservice{InstanceId: "instance1"}, Api: api, Hold: holdFor(&holdtest.Store{}), procCtx: stopped}
	records := 0
	recoverFact := op.RecoverDeliveries(func(context.Context, messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
		records++
		return messaging.MaxDeliveryLettered, nil
	})
	outcome, err := recoverFact(t.Context(), d)
	require.NoError(t, err)
	require.Equal(t, messaging.MaxDeliveryLettered, outcome)
	require.Equal(t, int32(3), api.calls.Load())
	require.Positive(t, ack.Progress.Load())
	require.Zero(t, ack.Acked.Load())
	require.Equal(t, 1, records)

	api.calls.Store(0)
	outcome, err = recoverFact(stopped, d)
	require.ErrorIs(t, err, storehold.ErrReleased)
	require.Empty(t, outcome)
	require.Zero(t, ack.Acked.Load())
}

type slowOwnershipWrite struct {
	progress *holdtest.Ack
	started  bool
}

func (s *slowOwnershipWrite) ApplyDeviceOwnership(ctx context.Context, _ string, _ []string, _ time.Time, _ uint64) (bool, error) {
	s.started = s.progress.Progress.Load() > 0
	if _, ok := ctx.Deadline(); !ok {
		return false, errors.New("unbounded write")
	}
	return true, nil
}

func TestOwnershipRecoveryProtectsFirstWrite(t *testing.T) {
	d := abandonedFact(t)
	msg, ack := holdtest.Msg("advisory", nil, messaging.MaxDeliver)
	d.Advisory, d.Final = msg, true
	api := &slowOwnershipWrite{progress: ack}
	op := &OwnershipProcessor{Microservice: &core.Microservice{InstanceId: "instance1"}, Api: api, Hold: holdFor(&holdtest.Store{})}
	recoverFact := op.RecoverDeliveries(func(context.Context, messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
		return messaging.MaxDeliveryLettered, nil
	})
	_, err := recoverFact(t.Context(), d)
	require.NoError(t, err)
	require.True(t, api.started, "the ACK window was already running before the first store call")
}
