// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package purge

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
)

// settleWindow is the window every test uses. Short enough to step over, long enough that
// a bug which restarts it on every pass cannot be mistaken for one that does not.
const settleWindow = 5 * time.Minute

// tokenHoldWindow is deliberately SHORTER than settleWindow in most tests, so a test that
// means to exercise settling is not silently satisfied by the token hold instead. The two
// windows are measured from different origins — settling from when the stores went quiet,
// the hold from the cut — and a test that could not tell them apart would pass whichever
// one broke.
const tokenHoldWindow = time.Minute

// fakeStore is a store whose outcome the test dictates.
//
// It exists so the coordinator's DECISIONS can be tested — when a purge completes, when
// the settle window holds it back, what the ledger records — without a real database on
// the far side of every one of them. The real relational store is exercised against real
// Postgres by the migration harness's purge drill, which is where a classification and a
// delete order can actually be wrong.
type fakeStore struct {
	name     string
	calls    int
	rows     int64
	deferred []string
	notes    []string
	err      error
	// failFor makes the store fail for one tenant only, so a test can have two tenants
	// in the same pass reach different outcomes through the same registered store.
	failFor string

	// erased records which tenants have already been swept, so rows are reported ONCE.
	erased map[string]bool
}

func (f *fakeStore) Name() string { return f.name }

// Erase honours the Store contract's idempotence: rows on the first call for a tenant,
// zero on every call after.
//
// 🔴 THAT DETAIL IS LOAD-BEARING AND WAS ORIGINALLY WRONG HERE. A fake that re-reports its
// rows on every pass makes the deletion record's row count look correct in tests while it
// reads 0 in production — because a purge can never complete on its first pass (the
// settle window has not elapsed), so the completing pass is always one where a real,
// idempotent store has nothing left to delete. The fake was the only reason that test
// passed.
func (f *fakeStore) Erase(_ context.Context, tenant string, _ time.Time) (Outcome, error) {
	f.calls++
	if f.failFor != "" && f.failFor == tenant {
		return Outcome{}, errors.New("this store is stuck for " + tenant)
	}
	if f.err != nil {
		return Outcome{}, f.err
	}
	if f.erased == nil {
		f.erased = map[string]bool{}
	}
	rows := f.rows
	if f.erased[tenant] {
		rows = 0
	}
	f.erased[tenant] = true
	return Outcome{Rows: rows, Deferred: f.deferred, Notes: f.notes}, nil
}

// harness is a coordinator over SQLite, with a clock the test moves.
type harness struct {
	t     *testing.T
	iam   *iam.Store
	coord *Coordinator
	clock time.Time
	reg   *prometheus.Registry
}

func newHarness(t *testing.T, stores ...Store) *harness {
	t.Helper()
	// Cancelling a sweep can discard the transaction's connection. Keep the
	// ledger across reconnects so the withdrawal and retry see the same rows.
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "purge.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, db.AutoMigrate(&iam.Tenant{}, &iam.TenantPurge{}, &iam.TenantPurgeStore{},
		&iam.PartitionConfig{}, &iam.VPartitionAssignment{}, &iam.TenantVPartitionOverride{}))

	mgr := &rdb.RdbManager{Database: db}
	store := iam.NewStore(mgr)
	h := &harness{t: t, iam: store, clock: time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC)}
	// A registry of its own, so the coordinator's gauges are readable here. Without it
	// MetricsRegisterer returns nil and promauto builds them UNREGISTERED — they would
	// still Set correctly and testutil.ToFloat64 would still read them, so the tests
	// below would pass either way; the registry is what lets a test also assert a metric
	// was EXPORTED under the name an alert would use.
	ms := &core.Microservice{FunctionalArea: "user-management"}
	h.reg = prometheus.NewRegistry()
	ms.UseMetricsRegistry(h.reg)
	h.coord = NewCoordinator(ms, store, mgr,
		stores, time.Minute, settleWindow, tokenHoldWindow, core.NewNoOpLifecycleCallbacks())
	h.coord.now = func() time.Time { return h.clock }
	return h
}

// deleteTenant creates a tenant and walks it through the real delete door.
func (h *harness) deleteTenant(token string) *iam.Tenant {
	h.t.Helper()
	ctx := context.Background()
	tenant := &iam.Tenant{Token: token}
	require.NoError(h.t, h.iam.CreateTenant(ctx, tenant))
	require.NoError(h.t, h.iam.BeginTenantPurge(ctx, tenant, h.clock))
	reloaded, err := h.iam.TenantByToken(ctx, token)
	require.NoError(h.t, err)
	return reloaded
}

// pass runs one coordinator pass over every purging tenant — the real loop, reached the
// way the ticker reaches it, minus the Postgres advisory lock SQLite has
// no equivalent for.
//
// 🔴 IT NO LONGER ASSERTS NoError, AND THE INVARIANT MOVED RATHER THAN WEAKENED. A pass now
// REPORTS the tenants it could not purge — partial when some failed, a plain failure when
// every one did, which for a single-tenant fixture is the same event — instead of only
// logging them. That reporting is the whole point: "falling behind on one tenant" and "not
// running at all" were indistinguishable while both were a log line and a nil return.
//
// So a non-nil return no longer means the pass aborted, and asserting on it here would only
// pin which fixtures happen to have one tenant. The thing that must not change is that a
// failing tenant does not STOP THE QUEUE, and that is asserted where it is actually visible:
// by every test whose later tenants still complete, TestATenantThePassCannotEvenStartDoes-
// NotAbortIt most directly. TestAPassReportsWhatItCouldNotPurge covers the return value.
func (h *harness) pass() {
	h.t.Helper()
	_ = h.coord.pass(context.Background())
}

// passResult is pass() for a test that wants to assert WHAT the pass reported.
func (h *harness) passResult() error {
	h.t.Helper()
	return h.coord.pass(context.Background())
}

// exists reports whether the tenant row is still there, which is the same question as
// "is the token still reserved".
func (h *harness) exists(token string) bool {
	h.t.Helper()
	var n int64
	require.NoError(h.t, h.coord.db.Database.Unscoped().Model(&iam.Tenant{}).
		Where("token = ?", token).Count(&n).Error)
	return n > 0
}

// ledger returns a tenant's ledger lines by store name.
func (h *harness) ledger(token string, epoch time.Time) map[string]iam.TenantPurgeStore {
	h.t.Helper()
	ctx := context.Background()
	rec, err := h.iam.PurgeRecordFor(ctx, token, epoch)
	require.NoError(h.t, err)
	lines, err := h.iam.PurgeStores(ctx, rec.ID)
	require.NoError(h.t, err)
	out := make(map[string]iam.TenantPurgeStore, len(lines))
	for _, l := range lines {
		out[l.Store] = l
	}
	return out
}

// TestTheInterlockRefusesATenantThatIsNotPurging is the guard core/tenantpurge.Sweep
// documents and deliberately cannot enforce.
//
// The assertion that matters is not the error — it is that the store was never ASKED.
// The sweep commits in one transaction, so by the time it has been called on a live
// tenant that tenant is completely and atomically gone, and an error afterwards is a
// report, not a defence.
//
// 🔴 THE TENANT HERE CARRIES AN EPOCH, AND THAT DETAIL IS THE TEST. Written the obvious
// way — a plain live tenant, assert an error — it passes with the lifecycle check
// DELETED, because a live tenant also has no epoch and the next guard refuses it for a
// different reason. Verified by mutation: removing the lifecycle check left the whole
// suite green. Giving this tenant an epoch leaves the lifecycle check as the only thing
// that can refuse it, and asserting on the lifecycle wording keeps it that way.
func TestTheInterlockRefusesATenantThatIsNotPurging(t *testing.T) {
	store := &fakeStore{name: "rdb"}
	h := newHarness(t, store)
	ctx := context.Background()

	live := &iam.Tenant{Token: "still-in-business"}
	require.NoError(t, h.iam.CreateTenant(ctx, live))
	// The epoch is stamped ON THE ROW, because the coordinator re-reads it — setting it
	// on the struct would be undone by the re-read and hand the epoch guard the refusal.
	require.NoError(t, h.coord.db.Database.Model(&iam.Tenant{}).
		Where("token = ?", live.Token).Update("purge_epoch", h.clock).Error)
	require.Equal(t, iam.PurgeActive, live.PurgeState)

	err := h.coord.PurgeTenant(ctx, live)
	require.Error(t, err)
	require.Contains(t, err.Error(), "still-in-business")
	require.Contains(t, err.Error(), "its lifecycle is",
		"the refusal must come from the lifecycle check, not from a later guard")
	require.Zero(t, store.calls, "an erasure must not be attempted for a tenant that is not purging")
	require.True(t, h.exists("still-in-business"))
}

// TestTheInterlockRefusesAPurgingTenantWithNoEpoch covers the other half. Without an
// epoch the deletion record has no identity — (token, epoch) is its key — so a purge that
// ran anyway would erase the data and have nowhere to record that it had.
func TestTheInterlockRefusesAPurgingTenantWithNoEpoch(t *testing.T) {
	store := &fakeStore{name: "rdb"}
	h := newHarness(t, store)
	ctx := context.Background()

	tenant := h.deleteTenant("acme")
	require.NoError(t, h.coord.db.Database.Model(&iam.Tenant{}).
		Where("token = ?", tenant.Token).Update("purge_epoch", nil).Error)

	err := h.coord.PurgeTenant(ctx, tenant)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no epoch")
	require.Zero(t, store.calls)
}

// TestAPendingStoreHoldsTheTokenForever is the honest-accounting property, and it is what
// stops this slice from claiming more than it does.
//
// A store that is registered but not yet built reports what it still holds on every pass.
// The purge therefore never completes and the token is never released — which is correct,
// because the tenant's data really is still in that store. The failure this prevents is
// the one where the store is simply not registered: then nothing reports anything, every
// registered store is clean, and the coordinator releases the token over data it never
// looked at.
func TestAPendingStoreHoldsTheTokenForever(t *testing.T) {
	clean := &fakeStore{name: "rdb", rows: 12}
	held := Pending{StoreName: "tsdb", Holds: "the event store still holds this tenant's telemetry"}
	h := newHarness(t, clean, held)

	tenant := h.deleteTenant("acme")
	for i := 0; i < 5; i++ {
		h.pass()
		h.clock = h.clock.Add(time.Hour)
	}

	require.True(t, h.exists("acme"), "a purge with an unerased store must never complete")

	lines := h.ledger("acme", *tenant.PurgeEpoch)
	require.True(t, lines["rdb"].Complete)
	require.False(t, lines["tsdb"].Complete)
	require.Contains(t, lines["tsdb"].Deferred, "the event store still holds",
		"the ledger must say what is retained, in words, on every purge")
	require.Empty(t, lines["tsdb"].Failure, "a pending store is a stated gap, not a transient failure")
}

// TestCompletionWaitsOutTheSettleWindow pins the difference between "the delete returned
// no error" and "nothing came back".
//
// A residual scan run immediately after a sweep can only see writes that were already in
// flight; a straggler admitted just before the ingest fence noticed the deletion lands
// afterwards. So one clean pass is not enough, and the token is not released until every
// store has been clean across the window.
func TestCompletionWaitsOutTheSettleWindow(t *testing.T) {
	h := newHarness(t, &fakeStore{name: "rdb", rows: 9})
	h.deleteTenant("acme")

	h.pass()
	require.True(t, h.exists("acme"), "one clean pass must not release the token")

	h.clock = h.clock.Add(settleWindow - time.Second)
	h.pass()
	require.True(t, h.exists("acme"), "a second short of the window is still short of it")

	h.clock = h.clock.Add(2 * time.Second)
	h.pass()
	require.False(t, h.exists("acme"), "once the window has elapsed the token is released")
}

// TestTheSettleWindowRunsFromTheFirstCleanPass pins the timestamp's carry-forward, which
// is the difference between a window that can elapse and one that cannot.
//
// If each pass restamped clean-since, "clean for five minutes" would be measured from the
// most recent pass and never reach the window — the purge would run forever while every
// store reported clean, which is a stall that looks exactly like healthy operation.
func TestTheSettleWindowRunsFromTheFirstCleanPass(t *testing.T) {
	h := newHarness(t, &fakeStore{name: "rdb"})
	tenant := h.deleteTenant("acme")
	first := h.clock

	// Several passes inside the window, none of which may move the timestamp.
	for i := 0; i < 3; i++ {
		h.pass()
		h.clock = h.clock.Add(time.Minute)
	}
	line := h.ledger("acme", *tenant.PurgeEpoch)["rdb"]
	require.NotNil(t, line.CleanSince)
	require.WithinDuration(t, first, *line.CleanSince, time.Second,
		"clean-since must date the FIRST clean pass, not the latest one")
}

// TestAStoreGoingDirtyRestartsTheSettleWindow is the other side of the same property.
// Carrying the timestamp forward is only safe while the store keeps reporting clean; a
// store that finds rows again has proved a writer is still live, and the window has to
// start over from that point rather than counting the quiet time before it.
func TestAStoreGoingDirtyRestartsTheSettleWindow(t *testing.T) {
	store := &fakeStore{name: "rdb"}
	h := newHarness(t, store)
	tenant := h.deleteTenant("acme")

	h.pass()
	firstClean := h.ledger("acme", *tenant.PurgeEpoch)["rdb"].CleanSince
	require.NotNil(t, firstClean)

	// A resurrection vector fires: something wrote for the tenant again.
	h.clock = h.clock.Add(time.Minute)
	store.err = errors.New("3 row(s) still identify as \"acme\" after the sweep")
	h.pass()
	dirty := h.ledger("acme", *tenant.PurgeEpoch)["rdb"]
	require.False(t, dirty.Complete)
	require.Nil(t, dirty.CleanSince, "a store that reports residue loses its clean-since")
	require.Contains(t, dirty.Failure, "still identify")

	// It settles again — and the window now runs from HERE, not from the first pass.
	h.clock = h.clock.Add(time.Minute)
	restart := h.clock
	store.err = nil
	h.pass()
	again := h.ledger("acme", *tenant.PurgeEpoch)["rdb"].CleanSince
	require.NotNil(t, again)
	require.WithinDuration(t, restart, *again, time.Second)

	// The elapsed time from the FIRST clean pass is now past the window, so a coordinator
	// that had kept the original timestamp would complete here. It must not.
	h.clock = h.clock.Add(settleWindow - time.Minute)
	h.pass()
	require.True(t, h.exists("acme"),
		"the window must be measured from the restart, or a resurrection buys nothing")
}

// Broker and KV erasure can discard pending agent kills while the relational
// rows they protect still exist. Only a clean relational sweep permits either.
func TestIncompleteRelationalPurgePreservesDependentStores(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		deferred []string
	}{
		{name: "failure", err: errors.New("connection refused")},
		{name: "deferral", deferred: []string{"residual rows"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rel := &fakeStore{name: StoreRelational, err: tc.err, deferred: tc.deferred}
			broker := &fakeStore{name: StoreBroker}
			kv := &fakeStore{name: StoreKeyValue}
			h := newHarness(t, rel, broker, kv)
			tenant := h.deleteTenant("acme")

			require.NoError(t, h.passResult())
			require.Equal(t, 1, rel.calls)
			assert.Zero(t, broker.calls, "broker erasure before relational cleanup")
			assert.Zero(t, kv.calls, "pending agent kill erased before relational cleanup")
			require.True(t, h.exists("acme"))
			line := h.ledger("acme", *tenant.PurgeEpoch)[StoreRelational]
			require.False(t, line.Complete)
			if tc.err != nil {
				require.Contains(t, line.Failure, tc.err.Error())
			} else {
				require.Contains(t, line.Deferred, tc.deferred[0])
			}

			// Time spent blocked cannot count towards settling.
			h.clock = h.clock.Add(settleWindow)
			rel.err, rel.deferred = nil, nil
			require.NoError(t, h.passResult())
			require.Equal(t, 2, rel.calls)
			require.Equal(t, 1, broker.calls)
			require.Equal(t, 1, kv.calls)
			line = h.ledger("acme", *tenant.PurgeEpoch)[StoreRelational]
			require.True(t, line.Complete)
			require.Empty(t, line.Failure)
			require.Empty(t, line.Deferred)
			require.True(t, h.exists("acme"), "the first clean pass starts the settle window")

			h.clock = h.clock.Add(settleWindow)
			require.NoError(t, h.passResult())
			require.False(t, h.exists("acme"))
		})
	}
}

// Once relational cleanup succeeds, an independent failure must not hide
// the other stores' results from an operator diagnosing a stuck purge.
func TestEveryStoreIsAskedEvenWhenOneFails(t *testing.T) {
	telemetry := &fakeStore{name: StoreTelemetry, err: errors.New("connection refused")}
	broker := &fakeStore{name: StoreBroker, rows: 4}
	h := newHarness(t, &fakeStore{name: StoreRelational}, telemetry, broker)
	tenant := h.deleteTenant("acme")

	h.pass()

	require.Equal(t, 1, telemetry.calls)
	require.Equal(t, 1, broker.calls)
	lines := h.ledger("acme", *tenant.PurgeEpoch)
	require.Contains(t, lines[StoreTelemetry].Failure, "connection refused")
	require.True(t, lines[StoreBroker].Complete)
	require.True(t, h.exists("acme"))
}

// TestCompletionRecordsWhatWasErasedAcrossEveryPass pins the number the deletion record
// cites as evidence — the one an operator and an auditor read as "how much was erased".
//
// The stores here delete on the FIRST pass and find nothing afterwards, which is what the
// Store contract requires of a real one. The completing pass is therefore always a pass
// that erased nothing, so a count taken from that pass alone reads zero. The record has to
// carry the running total, per store, across every pass of the purge.
func TestCompletionRecordsWhatWasErasedAcrossEveryPass(t *testing.T) {
	h := newHarness(t, &fakeStore{name: "rdb", rows: 100}, &fakeStore{name: "broker", rows: 5})
	tenant := h.deleteTenant("acme")
	epoch := *tenant.PurgeEpoch

	h.pass()
	require.EqualValues(t, 100, h.ledger("acme", epoch)["rdb"].Rows)

	// Two more passes, both finding nothing. Neither may erode the recorded figure.
	h.clock = h.clock.Add(time.Minute)
	h.pass()
	require.EqualValues(t, 100, h.ledger("acme", epoch)["rdb"].Rows,
		"a pass that deletes nothing must not overwrite what an earlier pass erased")

	h.clock = h.clock.Add(settleWindow + time.Second)
	h.pass()
	require.False(t, h.exists("acme"))

	rec, err := h.iam.PurgeRecordFor(context.Background(), "acme", epoch)
	require.NoError(t, err)
	require.NotNil(t, rec.CompletedAt)
	require.EqualValues(t, 105, rec.Rows)
}

// TestAStuckTenantDoesNotHoldUpTheQueue covers the pass loop: a purge that cannot finish
// must not stop one that can.
//
// The stuck tenant is FIRST in the queue, which is the arrangement that catches the
// plausible mistake — returning the tenant's error out of the pass instead of logging it
// would leave every tenant behind it unpurged, and on a queue drained oldest-first that
// means one wedged purge freezes every later deletion indefinitely.
func TestAStuckTenantDoesNotHoldUpTheQueue(t *testing.T) {
	kv := &fakeStore{name: StoreKeyValue}
	h := newHarness(t, &fakeStore{name: StoreRelational, failFor: "wedged"}, kv)
	h.deleteTenant("wedged")
	h.clock = h.clock.Add(time.Minute) // a later cut, so "wedged" sorts first
	h.deleteTenant("healthy")

	h.pass()
	h.clock = h.clock.Add(settleWindow + time.Second)
	h.pass()

	require.True(t, h.exists("wedged"), "the stuck tenant's token stays reserved")
	require.False(t, kv.erased["wedged"])
	require.True(t, kv.erased["healthy"])
	require.False(t, h.exists("healthy"), "a tenant behind a stuck one must still complete")
}

// TestATenantThePassCannotEvenStartDoesNotAbortIt is the isolation property at the level
// where it can actually break.
//
// A stuck STORE does not make PurgeTenant return an error — the failure is recorded in
// the ledger and the pass moves on — so the test above cannot see whether the pass
// tolerates an error at all. Verified by mutation: turning the pass's log-and-continue
// into a `return err` left that test green. What DOES error out of PurgeTenant is a
// tenant the coordinator refuses to touch, and the refusal is permanent, so a pass that
// aborted on it would freeze every later deletion on the instance forever.
func TestATenantThePassCannotEvenStartDoesNotAbortIt(t *testing.T) {
	h := newHarness(t, &fakeStore{name: "rdb"})
	h.deleteTenant("corrupt")
	h.clock = h.clock.Add(time.Minute) // a later cut, so "corrupt" sorts first
	h.deleteTenant("healthy")

	// A purging row whose epoch is missing: the coordinator refuses it outright, because
	// its deletion record would have no identity.
	require.NoError(t, h.coord.db.Database.Model(&iam.Tenant{}).
		Where("token = ?", "corrupt").Update("purge_epoch", nil).Error)

	h.pass()
	h.clock = h.clock.Add(settleWindow + time.Second)
	h.pass()

	require.True(t, h.exists("corrupt"), "a tenant the coordinator refuses keeps its token")
	require.False(t, h.exists("healthy"), "a refusal must not stop the rest of the queue")
}

// TestAPassReportsWhatItCouldNotPurge pins the outcome the pass now returns, which nothing
// else asserts once the harness stopped requiring NoError.
//
// Three cases, because the interesting one is only interesting against the other two: a clean
// pass reports nothing, a pass where SOME tenants failed reports partial, and a pass where
// EVERY tenant failed reports a plain failure. That last distinction is what keeps "the
// dependency is down" off the same series as "one tenant is wedged" — the first is one cause
// and pages, the second is a backlog and does not.
func TestAPassReportsWhatItCouldNotPurge(t *testing.T) {
	t.Run("a clean pass reports nothing", func(t *testing.T) {
		h := newHarness(t, &fakeStore{name: "rdb"})
		h.deleteTenant("healthy")
		require.NoError(t, h.passResult())
	})

	t.Run("every tenant failing is a failure, not a partial", func(t *testing.T) {
		// TWO tenants, deliberately: core.PassResult refuses the all-failed inference from a
		// population of one, because one item failing says nothing about a common cause —
		// and a single purging tenant is this coordinator's ordinary state.
		h := newHarness(t) // no stores registered: the coordinator refuses every tenant
		h.deleteTenant("acme")
		h.clock = h.clock.Add(time.Minute)
		h.deleteTenant("globex")
		err := h.passResult()
		require.Error(t, err)
		assert.NotErrorIs(t, err, core.ErrPassPartial,
			"with every tenant refused there is one cause, and it belongs on the failure series")
	})

	t.Run("a single wedged tenant is a backlog, not an outage", func(t *testing.T) {
		h := newHarness(t)
		h.deleteTenant("acme")
		err := h.passResult()
		require.Error(t, err)
		assert.ErrorIs(t, err, core.ErrPassPartial,
			"one purging tenant is the common case here; treating its failure as 'everything "+
				"is down' would page every minute for one stuck deletion")
	})

	t.Run("some tenants failing is a partial", func(t *testing.T) {
		h := newHarness(t, &fakeStore{name: "rdb"})
		h.deleteTenant("corrupt")
		h.clock = h.clock.Add(time.Minute)
		h.deleteTenant("healthy")
		// A purging row with no epoch is one the coordinator refuses outright.
		require.NoError(t, h.coord.db.Database.Model(&iam.Tenant{}).
			Where("token = ?", "corrupt").Update("purge_epoch", nil).Error)

		err := h.passResult()
		require.Error(t, err)
		assert.ErrorIs(t, err, core.ErrPassPartial,
			"one refused tenant among several is a backlog, not an outage")
	})
}

// TestACoordinatorWithNoStoresRefusesToCompleteAnything is the failure this whole design
// exists to make impossible, arriving through the coordinator rather than through a store.
//
// With no stores registered, every completeness check passes vacuously: nothing reports
// anything unclean, so `allClean` stays true, and the settle window is measured against a
// zero-value timestamp that is always long elapsed. Without an explicit refusal the purge
// completes on its FIRST pass, releasing the token and recording an erasure having asked
// nobody — the most reassuring possible route to the exact outcome ADR-077 exists to
// prevent. Confirmed by removing the guard: this tenant's token was released immediately.
func TestACoordinatorWithNoStoresRefusesToCompleteAnything(t *testing.T) {
	h := newHarness(t)
	h.deleteTenant("acme")

	h.pass()
	h.clock = h.clock.Add(settleWindow + time.Hour)
	h.pass()

	require.True(t, h.exists("acme"),
		"a coordinator that asks nobody must never conclude a tenant's data is gone")
}

// TestTheSettleWindowIsMeasuredFromTheLASTStoreToGoClean pins which of several clean-since
// timestamps constrains completion.
//
// 🔴 THIS PROPERTY WAS UNTESTED AND A MUTATION TO EARLIEST-CLEAN SEMANTICS STAYED GREEN.
// Every other multi-store test has its stores go clean at the same frozen instant, so max
// and min are indistinguishable there. Staggering them is the whole test: taking the
// earliest would let a store that cleaned seconds ago ride out on a peer that has been
// clean for far longer, and release the token while the newly-clean store is still inside
// the window that exists to catch a straggler.
func TestTheSettleWindowIsMeasuredFromTheLASTStoreToGoClean(t *testing.T) {
	early := &fakeStore{name: "rdb"}
	late := &fakeStore{name: "broker", err: errors.New("not yet")}
	h := newHarness(t, early, late)
	tenant := h.deleteTenant("acme")
	epoch := *tenant.PurgeEpoch

	// rdb goes clean now; broker is still failing.
	h.pass()
	require.NotNil(t, h.ledger("acme", epoch)["rdb"].CleanSince)
	require.Nil(t, h.ledger("acme", epoch)["broker"].CleanSince)

	// Most of the window passes with only rdb clean, then broker settles.
	h.clock = h.clock.Add(settleWindow - time.Second)
	late.err = nil
	h.pass()
	require.NotNil(t, h.ledger("acme", epoch)["broker"].CleanSince)

	// rdb has now been clean for longer than the window; broker for a second. Completion
	// must wait for BROKER, so a coordinator taking the earliest timestamp completes here.
	h.clock = h.clock.Add(2 * time.Second)
	h.pass()
	require.True(t, h.exists("acme"),
		"the window runs from the last store to go clean, not the first")

	// Once broker has served the full window, it completes.
	h.clock = h.clock.Add(settleWindow)
	h.pass()
	require.False(t, h.exists("acme"))
}

// TestTheTokenIsHeldUntilNoPreDeletionSessionCanWrite pins the second window, which the
// settle window cannot substitute for.
//
// Completion is what REMOVES the fence: every device-plane gate resolves the tenant's
// lifecycle through user-management, and an unknown tenant reads as not deleted, so the
// moment the row goes the released token is admitted again. A device whose session
// predates the delete keeps its broker credential until that credential expires, so its
// writes would land under the released token and be inherited by the successor. Stores
// going quiet says nothing about that — the quiet is exactly what a device between
// reports looks like.
func TestTheTokenIsHeldUntilNoPreDeletionSessionCanWrite(t *testing.T) {
	h := newHarness(t, &fakeStore{name: "rdb", rows: 3})
	// A hold well past the settle window, so settling cannot be what releases the token.
	h.coord.tokenHold = settleWindow * 10
	h.deleteTenant("acme")

	h.pass()
	h.clock = h.clock.Add(settleWindow + time.Second)
	h.pass()
	require.True(t, h.exists("acme"),
		"clean and settled is not sufficient: the fence disappears when the row does")

	h.clock = h.clock.Add(settleWindow * 10)
	h.pass()
	require.False(t, h.exists("acme"))
}

// slowStore erases rows on its first call and takes `takes` of the harness clock to do it,
// the way a large tenant's relational sweep does.
type slowStore struct {
	name  string
	h     *harness
	takes time.Duration
	calls int
}

func (s *slowStore) Name() string { return s.name }

func (s *slowStore) Erase(context.Context, string, time.Time) (Outcome, error) {
	s.calls++
	if s.calls == 1 {
		s.h.clock = s.h.clock.Add(s.takes)
		return Outcome{Rows: 5}, nil
	}
	return Outcome{}, nil
}

func TestFuturePurgeEpochHoldsTokenUntilEpochPlusHold(t *testing.T) {
	h := newHarness(t, &fakeStore{name: StoreRelational})
	epoch := *h.deleteTenant("acme").PurgeEpoch
	// The clock is corrected before erasure. The token hold still has to
	// cover the recorded cut, even when the stores finish a day earlier.
	h.clock = epoch.Add(-24 * time.Hour)
	require.NoError(t, h.passResult())
	require.Zero(t, gaugeValue(t, h.reg, oldestAgeMetric))

	h.clock = h.clock.Add(settleWindow)
	require.NoError(t, h.passResult())
	rec, err := h.iam.PurgeRecordFor(t.Context(), "acme", epoch)
	require.NoError(t, err)
	require.NotNil(t, rec.ErasedAt)
	require.Nil(t, rec.CompletedAt)
	require.True(t, h.exists("acme"))

	release := epoch.Add(tokenHoldWindow + MintSlack)
	h.clock = release.Add(-time.Microsecond)
	require.NoError(t, h.passResult())
	require.True(t, h.exists("acme"))
	h.clock = release
	require.NoError(t, h.passResult())
	require.False(t, h.exists("acme"))
	clean, ok := sample(t, h.reg, metricPrefix+"clean_duration_seconds", nil)
	require.True(t, ok)
	require.Zero(t, clean.GetHistogram().GetSampleSum())
}

// TestTheTokenHoldCoversCredentialsMintedDuringASlowSweep pins that clean-since dates the end
// of the pass that erased rows, not its start, and that the hold runs from it.
//
// Until the sweep commits, the tenant's credential rows exist and a broker credential can be
// minted from them, valid for the full hold from that moment. A sweep that runs for two hours
// therefore leaves credentials valid until two hours past the epoch plus the hold. Stamped at
// the start of the pass, or held from the epoch, the token would be released while they are
// still live.
func TestTheTokenHoldCoversCredentialsMintedDuringASlowSweep(t *testing.T) {
	h := newHarness(t)
	store := &slowStore{name: "rdb", h: h, takes: 2 * time.Hour}
	h.coord.stores = []Store{store}
	h.coord.tokenHold = 12 * time.Hour
	tenant := h.deleteTenant("acme")
	epoch := *tenant.PurgeEpoch

	h.pass()
	sweptAt := epoch.Add(2 * time.Hour)
	line := h.ledger("acme", epoch)["rdb"]
	require.NotNil(t, line.CleanSince)
	require.True(t, line.CleanSince.Equal(sweptAt),
		"clean-since must date the end of the pass that erased rows (%s), got %s", sweptAt, *line.CleanSince)

	// Twelve hours and a bit after the epoch: past a hold counted from the epoch, but a
	// credential minted just before the sweep committed is still valid.
	h.clock = epoch.Add(12*time.Hour + time.Minute)
	h.pass()
	require.True(t, h.exists("acme"),
		"the token must stay held while a credential minted before the sweep committed can still be valid")

	h.clock = sweptAt.Add(12 * time.Hour).Add(MintSlack).Add(time.Second)
	h.pass()
	require.False(t, h.exists("acme"), "once every such credential has expired the token is released")
}

// TestAnIncompleteLineForAnUnregisteredStoreBlocksCompletion covers de-registering or
// renaming a store mid-purge.
//
// Completion consults the CURRENT store set, so a store dropped from it stops being asked
// while its ledger line — saying in words that the tenant's data is still somewhere —
// stays in the record. The purge would then complete over its own written contradiction.
func TestAnIncompleteLineForAnUnregisteredStoreBlocksCompletion(t *testing.T) {
	held := Pending{StoreName: "tsdb", Holds: "the event store still holds this tenant's telemetry"}
	h := newHarness(t, &fakeStore{name: "rdb"}, held)
	tenant := h.deleteTenant("acme")
	epoch := *tenant.PurgeEpoch

	h.pass()
	require.False(t, h.ledger("acme", epoch)["tsdb"].Complete)

	// The store is dropped from the set — a de-registration, or the rename that the
	// persisted ledger key makes indistinguishable from one.
	h.coord.stores = []Store{&fakeStore{name: "rdb"}}
	h.clock = h.clock.Add(settleWindow + tokenHoldWindow + time.Hour)
	h.pass()

	require.True(t, h.exists("acme"),
		"a ledger line naming retained data must block completion even once nobody asks that store")
	rec, err := h.iam.PurgeRecordFor(context.Background(), "acme", epoch)
	require.NoError(t, err)
	require.Nil(t, rec.CompletedAt, "the record must not be stamped complete above its own contradiction")
}

// TestStillPurgingIsTheInterlockTheSweepCarriesInItsOwnTransaction covers the predicate
// handed to the relational sweep.
//
// The coordinator's re-read proves the token was safe a moment ago. This proves it under
// the deleting transaction's own snapshot, which is the claim that actually matters:
// between the two, a peer replica whose advisory lock lapsed can complete the purge and an
// operator can create a new tenant at the reclaimed token. The sweep erases every schema
// at once and commits, so "safe a moment ago" is not good enough.
func TestStillPurgingIsTheInterlockTheSweepCarriesInItsOwnTransaction(t *testing.T) {
	h := newHarness(t, &fakeStore{name: "rdb"})
	ctx := context.Background()
	db := h.coord.db.Database

	h.deleteTenant("purging-now")
	require.NoError(t, h.iam.CreateTenant(ctx, &iam.Tenant{Token: "live-tenant"}))

	require.NoError(t, StillPurging("purging-now")(db))

	err := StillPurging("live-tenant")(db)
	require.Error(t, err, "a token naming a LIVE tenant must abort the sweep before a row is touched")
	require.Contains(t, err.Error(), "live-tenant")

	err = StillPurging("never-existed")(db)
	require.Error(t, err, "a token naming nothing must abort too — it would match unset tenant columns")
}

// reappearingStore is a store that goes quiet, then finds rows again.
//
// It is the shape no other fake here can produce, and the shape the settle window exists
// to survive: a store that is legitimately clean for a while and then has real data show
// up. The telemetry store is the first that can do it — it reports clean over a telemetry
// database that does not exist yet, and starts finding rows once the cluster is restored
// underneath it.
type reappearingStore struct {
	name string
	// rowsOnCall dictates the rows reported per call, indexed from 1. Calls past the end
	// report zero, which is what a real store does once it has nothing left.
	rowsOnCall map[int]int64
	calls      int
}

func (r *reappearingStore) Name() string { return r.name }

func (r *reappearingStore) Erase(context.Context, string, time.Time) (Outcome, error) {
	r.calls++
	// Always CLEAN — nothing deferred. That is the point: this store never says it is
	// holding anything, it just quietly has rows to delete.
	return Outcome{Rows: r.rowsOnCall[r.calls]}, nil
}

// TestRowsAppearingLateRestartTheSettleWindow is the assertion that the settle window
// measures what it claims to.
//
// 🔴 Clean() MEANS "NOTHING DEFERRED", NOT "FOUND NOTHING". A store that swept rows and
// then read back none is clean by that definition — so without care, the window keeps
// running from the moment the store FIRST went quiet, and a purge can complete on a
// window measured from before the data it just deleted ever existed. Settling is supposed
// to establish that everything already admitted has stopped arriving, and rows arriving is
// precisely the evidence that it has not.
//
// The store below is clean on every pass and reports rows only on the third, which is the
// one arrangement that tells the two behaviours apart: carry-through completes on that
// pass, restarting does not.
func TestRowsAppearingLateRestartTheSettleWindow(t *testing.T) {
	store := &reappearingStore{name: "tsdb", rowsOnCall: map[int]int64{3: 42}}
	h := newHarness(t, store)
	tenant := h.deleteTenant("acme")

	// Two quiet passes establish a clean-since, then time moves past BOTH windows — so
	// the only thing that can hold the purge open from here is the late rows.
	h.pass()
	h.clock = h.clock.Add(time.Minute)
	h.pass()
	h.clock = h.clock.Add(settleWindow + tokenHoldWindow + time.Minute)

	// The third pass finds rows. It is clean when it ends, and under carry-through that
	// is enough to complete on the spot.
	h.pass()
	require.True(t, h.exists("acme"),
		"the store had this tenant's rows on the pass that just ran, so its clean-since cannot "+
			"predate them — completing here releases the token on a window measured from before "+
			"the data existed")
	assert.Equal(t, h.clock, *h.ledger("acme", *tenant.PurgeEpoch)["tsdb"].CleanSince,
		"the window must restart at the pass that found rows, not carry an older timestamp")

	// And it completes normally once the restarted window has actually elapsed.
	h.clock = h.clock.Add(settleWindow + time.Minute)
	h.pass()
	assert.False(t, h.exists("acme"),
		"a full settle window has elapsed since the last pass that found anything, so the purge "+
			"must complete — the restart is a delay, not a deadlock")
}

// TestANoteReachesTheLedgerWithoutBlockingCompletion is the whole contract of the note
// column in one test: a store may say what it declined to look at, and saying it must not
// hold the purge open.
//
// The two must be asserted TOGETHER. A note that never reached the ledger would be a silent
// no-op, and a note that blocked completion would be a deferral under a different name —
// and each of those failures passes a test that only checks for the other.
func TestANoteReachesTheLedgerWithoutBlockingCompletion(t *testing.T) {
	const note = "the exempted key-value buckets were not scanned"
	store := &fakeStore{name: "kv", rows: 3, notes: []string{note}}
	h := newHarness(t, store)
	tenant := h.deleteTenant("acme")

	h.pass()
	line := h.ledger("acme", *tenant.PurgeEpoch)["kv"]
	require.Equal(t, note, line.Note, "the note must be recorded on the ledger line")
	require.True(t, line.Complete, "a note must not stop a store reporting complete")
	require.Empty(t, line.Deferred, "a note is not a deferral")
	require.NotNil(t, line.CleanSince, "a store carrying only a note is clean")

	// And the purge itself must be able to finish. This is the assertion that would catch a
	// note wired into Outcome.Clean by mistake — the ledger line above would look identical.
	h.clock = h.clock.Add(settleWindow + tokenHoldWindow)
	h.pass()
	require.False(t, h.exists("acme"), "a tenant whose only residue is a NOTE must complete its purge")
}

// TestANoteIsRecordedOnAPassThatDidNotComplete pins that the note is captured BEFORE the
// early return for a store that is not clean — not only on the happy path.
//
// This is the case where a reader needs it most. A pass that ended with data still held is
// exactly when someone goes looking at the record, and a note that survived only clean passes
// would be missing from every line they actually read.
//
// The error path is the same assignment and returns two lines later, so it is covered by the
// same placement. It is not asserted separately because no store returns a note alongside an
// error today — a fake that did would be pinning a shape nothing produces.
func TestANoteIsRecordedOnAPassThatDidNotComplete(t *testing.T) {
	const note = "the telemetry database does not exist"
	store := &fakeStore{
		name:     "tsdb",
		notes:    []string{note},
		deferred: []string{"the rollup continuous aggregate still holds this tenant's rows"},
	}
	h := newHarness(t, store)
	tenant := h.deleteTenant("acme")

	h.pass()
	line := h.ledger("acme", *tenant.PurgeEpoch)["tsdb"]
	require.Equal(t, note, line.Note, "a pass that did not complete must still record what the store skipped")
	require.NotEmpty(t, line.Deferred, "the deferral must still be recorded alongside it")
	require.False(t, line.Complete)
	require.NotEqual(t, line.Note, line.Deferred, "a note and a deferral are different claims")
}

// TestANoteIsClearedWhenItNoLongerApplies covers the rewrite semantics from the coordinator's
// side. A ledger line is REWRITTEN each pass rather than appended, so a note left behind by an
// earlier pass would keep asserting something about the instance that has since changed —
// "there is no telemetry database here" reads very differently after one is restored.
func TestANoteIsClearedWhenItNoLongerApplies(t *testing.T) {
	store := &fakeStore{name: "tsdb", notes: []string{"the telemetry database does not exist"}}
	h := newHarness(t, store)
	tenant := h.deleteTenant("acme")

	h.pass()
	require.NotEmpty(t, h.ledger("acme", *tenant.PurgeEpoch)["tsdb"].Note)

	store.notes = nil
	h.pass()
	require.Empty(t, h.ledger("acme", *tenant.PurgeEpoch)["tsdb"].Note,
		"a note that no longer applies must be cleared, not carried forward from the previous pass")
}

// fencingStore is a store that plants an erasure fence, so the coordinator's
// fence-lifting step has something to drive.
type fencingStore struct {
	fakeStore
	lifted   []string
	liftErr  error
	liftedAt time.Time
}

func (f *fencingStore) LiftFence(_ context.Context, tenant string, at time.Time) error {
	if f.liftErr != nil {
		return f.liftErr
	}
	f.lifted = append(f.lifted, tenant)
	f.liftedAt = at
	return nil
}

// 🔴 A TOKEN RELEASED BEHIND A STANDING FENCE IS A TENANT THAT CAN NEVER WRITE, and
// nothing would be missing to say why — every area would simply refuse, silently, for the
// life of the instance. So a store that cannot lift its fence must stop the completion
// rather than be logged past.
func TestAStoreThatCannotLiftItsFenceBlocksCompletion(t *testing.T) {
	stuck := &fencingStore{fakeStore: fakeStore{name: "rdb"}, liftErr: errors.New("database is away")}
	h := newHarness(t, stuck)
	tenant := h.deleteTenant("acme")
	epoch := *tenant.PurgeEpoch

	h.pass()
	h.clock = h.clock.Add(settleWindow + tokenHoldWindow + time.Hour)
	h.pass()

	require.True(t, h.exists("acme"),
		"the token was released while this area's fence still stands, so a successor at it "+
			"could never write and no row would say why")
	rec, err := h.iam.PurgeRecordFor(context.Background(), "acme", epoch)
	require.NoError(t, err)
	require.Nil(t, rec.CompletedAt)
}

// The positive half: a store that CAN lift is asked exactly once, for the right tenant,
// and the purge then completes. Without this, the test above passes for a coordinator
// that never completes anything.
func TestEveryFencingStoreIsLiftedBeforeTheTokenIsReleased(t *testing.T) {
	lifter := &fencingStore{fakeStore: fakeStore{name: "rdb"}}
	plain := &fakeStore{name: "kv"}
	h := newHarness(t, lifter, plain)
	h.deleteTenant("acme")

	h.pass()
	require.Empty(t, lifter.lifted, "the fence was lifted on a pass that did not complete the purge")

	h.clock = h.clock.Add(settleWindow + tokenHoldWindow + time.Hour)
	h.pass()

	require.False(t, h.exists("acme"), "the purge did not complete, so this proves nothing")
	require.Equal(t, []string{"acme"}, lifter.lifted,
		"the fence-planting store was not asked to lift, so the token was released behind a "+
			"standing fence")
}

// gaugeValue reads one of the coordinator's gauges out of the harness registry BY NAME —
// the same string an alert rule would carry — rather than off the struct field.
//
// 🔑 Reading the field would pass for a gauge that was never registered, and an
// unregistered gauge Sets and reads exactly like a registered one (see MetricsRegisterer:
// promauto builds it, registers it nowhere, and it still counts). A metric nothing can
// scrape is indistinguishable from a working one at the call site, which is precisely the
// failure these tests exist to prevent.
func gaugeValue(t *testing.T, reg *prometheus.Registry, name string) float64 {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			return m.GetGauge().GetValue()
		}
	}
	t.Fatalf("no gauge named %q was registered; the ones that were: %v", name, gatheredNames(reg))
	return 0
}

func gatheredNames(reg *prometheus.Registry) []string {
	families, _ := reg.Gather()
	out := make([]string, 0, len(families))
	for _, f := range families {
		out = append(out, f.GetName())
	}
	return out
}

const (
	inFlightMetric  = "devicechain_usermanagement_tenant_purge_in_flight"
	oldestAgeMetric = "devicechain_usermanagement_tenant_purge_oldest_age_seconds"
)

// TestAPurgeThatCanNeverFinishIsVISIBLEEvenThoughItsPassCOMPLETES is the whole point of
// these gauges, and it asserts both halves of the discrepancy in one test on purpose.
//
// 🔴 THE PASS SUCCEEDS. A tenant whose store never goes clean is visited on every pass,
// produces no error, and leaves the pass COMPLETE — so the periodic task's own
// last-success gauge keeps moving while the tenant's data is not erased. Asserting only
// that the age gauge rises would leave the reader to take that on trust; asserting that
// the pass returned nil ALONGSIDE it is what shows the two signals disagreeing, which is
// the reason the domain gauge has to exist at all.
func TestAPurgeThatCanNeverFinishIsVisibleEvenThoughItsPassCompletes(t *testing.T) {
	// A store that never reports clean: the purge can never complete.
	h := newHarness(t, &fakeStore{name: "never-clean", rows: 1})
	h.deleteTenant("acme")

	require.NoError(t, h.passResult(), "the pass itself succeeds")
	require.EqualValues(t, 1, gaugeValue(t, h.reg, inFlightMetric))

	// A week later the purge is no closer, and the pass is still clean.
	h.clock = h.clock.Add(7 * 24 * time.Hour)
	require.NoError(t, h.passResult(), "still no error after a week")

	require.EqualValues(t, 1, gaugeValue(t, h.reg, inFlightMetric),
		"the deletion is still open")
	age := gaugeValue(t, h.reg, oldestAgeMetric)
	require.InDelta(t, (7 * 24 * time.Hour).Seconds(), age, float64(time.Hour/time.Second),
		"the age gauge must show a week; this is the only signal that anything is wrong")
}

// A completed purge leaves nothing behind for the gauges to report, because completion is
// what removes the row they count.
func TestTheGaugesReturnToZeroWhenNothingIsPurging(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, h.passResult())
	require.EqualValues(t, 0, gaugeValue(t, h.reg, inFlightMetric))
	require.EqualValues(t, 0, gaugeValue(t, h.reg, oldestAgeMetric))
}

// 🔴 THE OLDEST IS FOUND BY SCANNING, NOT BY TAKING THE FIRST ROW, and this is the test
// that can tell the difference.
//
// TenantsPurging orders by purge_epoch, so tenants[0] looks like the oldest and is, for
// every tenant that has an epoch. A purging tenant with a NULL epoch is the exception, and
// it sorts FIRST on SQLite and LAST on Postgres — so an implementation that trusted the
// first row would read the NULL row here (and report an age of zero, the most reassuring
// possible answer) while behaving correctly in production. The tests run on SQLite and
// production runs on Postgres, which is the arrangement where that gap is least likely to
// be noticed.
func TestTheOldestPurgeIsFoundEvenWhenAnEpochlessTenantSortsAheadOfIt(t *testing.T) {
	h := newHarness(t, &fakeStore{name: "never-clean", rows: 1})
	h.deleteTenant("acme")
	h.clock = h.clock.Add(48 * time.Hour)

	// A second purging tenant with NO epoch, which is refused by PurgeTenant but still
	// appears in the work list — and sorts ahead of acme on this database.
	sys := core.WithSystemContext(context.Background())
	require.NoError(t, h.coord.db.DB(sys).Create(&iam.Tenant{
		Token: "epochless", PurgeState: iam.PurgePurging,
	}).Error)

	h.pass()

	require.EqualValues(t, 2, gaugeValue(t, h.reg, inFlightMetric))
	require.InDelta(t, (48 * time.Hour).Seconds(), gaugeValue(t, h.reg, oldestAgeMetric),
		float64(time.Hour/time.Second),
		"the epochless tenant must be skipped, not treated as the oldest")
}

// cancellingStore cancels the pass's context the first time it is asked to erase, so a
// test can reach the one path where WHEN the gauges are written matters.
type cancellingStore struct {
	name   string
	cancel context.CancelFunc
	calls  int
}

func (c *cancellingStore) Name() string { return c.name }

func (c *cancellingStore) Erase(_ context.Context, _ string, _ time.Time) (Outcome, error) {
	c.calls++
	if c.calls == 1 {
		c.cancel()
	}
	return Outcome{Rows: 1}, nil
}

// TestACancelledPassStillLeavesTheInFlightPictureItRead pins the reason observe is called
// where it is, rather than leaving that to a comment.
//
// 🔴 WITHOUT THIS TEST THE PLACEMENT IS UNTESTED, AND IT WAS. Moving the observe call from
// before the sweep to after it changed nothing any test could see — the mutant survived —
// because every other test here runs a pass that reaches the end, and at the end the two
// positions publish the identical slice. The only path that distinguishes them is a pass
// that returns EARLY, which is the tenant loop's ctx.Done() check, which needs a sweep
// that cancels partway and a second tenant for the loop to notice before reaching.
//
// The consequence it protects is small but real: a service being shut down, or restarted
// repeatedly, would otherwise leave these gauges holding whatever the last pass that ran
// to completion saw — which for a purge that began during the churn is a reading of zero
// open deletions while one is open.
func TestACancelledPassStillLeavesTheInFlightPictureItRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h := newHarness(t, &cancellingStore{name: "cancels", cancel: cancel})
	h.deleteTenant("acme")
	h.deleteTenant("globex")
	h.clock = h.clock.Add(72 * time.Hour)

	err := h.coord.pass(ctx)
	require.ErrorIs(t, err, context.Canceled, "the pass must have returned early, or this test proves nothing")

	require.EqualValues(t, 2, gaugeValue(t, h.reg, inFlightMetric),
		"the pass read two open deletions before it was cancelled; the gauge must say so")
	require.InDelta(t, (72 * time.Hour).Seconds(), gaugeValue(t, h.reg, oldestAgeMetric),
		float64(time.Hour/time.Second), "and the age it read, too")
}

// peerAfter records the relational line incomplete, as an overlapping peer pass
// would, the first time the coordinator reaches the wrapped store after `after`
// has run. Name() is read between the per-store transactions, never inside one.
type peerAfter struct {
	Store
	after *fakeStore
	fire  func()
}

func (p *peerAfter) Name() string {
	if p.after.calls > 0 && p.fire != nil {
		p.fire()
		p.fire = nil
	}
	return p.Store.Name()
}

// The pass lock is a session lease, so a peer pass can record the relational
// sweep incomplete after this pass recorded it clean. The dependent stores
// re-check the committed relational line under the open-purge lock rather
// than trusting this pass's own result.
func TestAPeerIncompleteRelationalLineHoldsLaterStores(t *testing.T) {
	rel := &fakeStore{name: StoreRelational}
	telemetry := &fakeStore{name: StoreTelemetry}
	broker := &fakeStore{name: StoreBroker}
	kv := &fakeStore{name: StoreKeyValue}
	wrapped := &peerAfter{Store: broker, after: telemetry}
	h := newHarness(t, rel, telemetry, wrapped, kv)
	tenant := h.deleteTenant("acme")
	wrapped.fire = func() {
		ctx := context.Background()
		rec, err := h.iam.PurgeRecordFor(ctx, "acme", *tenant.PurgeEpoch)
		require.NoError(t, err)
		now := h.clock.UTC()
		require.NoError(t, h.iam.RecordPurgeStore(ctx, &iam.TenantPurgeStore{
			TenantPurgeID: rec.ID, Store: StoreRelational, Failure: "peer: connection refused",
			AttemptedAt: now, UpdatedAt: now.Add(time.Second),
		}))
	}

	require.NoError(t, h.passResult())
	require.Equal(t, 1, rel.calls)
	require.Equal(t, 1, telemetry.calls)
	assert.Zero(t, broker.calls, "broker erased over a peer's incomplete relational line")
	assert.Zero(t, kv.calls, "pending agent kill erased over a peer's incomplete relational line")
	require.True(t, h.exists("acme"))
	require.Equal(t, 1.0, blockedGauge(t, h, StoreRelational, ReasonError),
		"the held pass must publish the relational line that holds it, not its own clean result")
}

// A store that failed on an earlier pass and is not asked on this one, because the
// relational sweep is not clean, has not recovered: the gauge keeps it blocked.
func TestAHeldStoreStaysBlockedInTheGauge(t *testing.T) {
	rel := &fakeStore{name: StoreRelational}
	kv := &fakeStore{name: StoreKeyValue, err: errors.New("kv down")}
	h := newHarness(t, rel, kv)
	h.deleteTenant("acme")

	h.pass()
	require.Equal(t, 1.0, blockedGauge(t, h, StoreKeyValue, ReasonError))

	rel.err = errors.New("connection refused")
	h.pass()
	require.Equal(t, 1, kv.calls, "the KV store must not be asked while the relational sweep is failing")
	require.Equal(t, 1.0, blockedGauge(t, h, StoreRelational, ReasonError))
	require.Equal(t, 1.0, blockedGauge(t, h, StoreKeyValue, ReasonError),
		"a held store read as recovered would clear its alert")
}
