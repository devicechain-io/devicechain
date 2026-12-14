// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package purge

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
)

// coordinatorLockName namespaces the advisory lock this coordinator holds while a pass
// runs. Namespaced per concern so it never blocks the migration lock or any other job's.
const coordinatorLockName = "user-management-tenant-purge"

// Coordinator drives every purging tenant towards erasure and then releases its token.
//
// # Why the tenant row is the work list
//
// There is no queue and no fact to lose. A purge is "there is a row in iam_tenants whose
// purge_state is purging", so a dropped message, a coordinator that died mid-sweep, a
// store that was down for a week, and a replica that was rescheduled all converge on the
// next pass. The work list ends when the row is removed, which is the same act that
// releases the token — so there is no state in which the platform believes a purge is
// finished and the row still says otherwise.
//
// # Why a try-lock rather than a claim
//
// Every replica runs this loop. A blocking acquire would not prevent concurrent work, it
// would QUEUE it: each replica would run the whole pass in turn, sweeping tenants a peer
// had just swept. A non-blocking acquire means one replica does the pass and the others
// return immediately and try again next tick.
//
// A per-tenant CAS claim would allow replicas to work different tenants in parallel, and
// it is deliberately not used: the claim would have to be taken BEFORE the sweep and
// released after, so a replica killed mid-sweep would leave a claim nothing clears, and
// the purge would stall until someone noticed. A pass is short, purges are rare, and a
// stalled purge is the one failure mode this design cannot tolerate quietly.
type Coordinator struct {
	// The embedded task supplies the lifecycle octet, the schedule and the pass metrics.
	// It is built WithImmediateFirstPass: an operator who just deleted a tenant is
	// watching, and a purge that appears to do nothing for a minute is indistinguishable
	// from one that is broken.
	*core.PeriodicTask

	iam    *iam.Store
	db     *rdb.RdbManager
	stores []Store

	// settle is how long every store must have been reporting clean before the purge can
	// complete — see iam.TenantPurgeStore.CleanSince for why one clean observation is not
	// the claim it looks like.
	settle time.Duration
	// tokenHold is how long the token stays reserved after the purge went clean (never
	// counted from earlier than the cut; see Waiting). It covers what settling cannot: a
	// device session whose broker credential was minted before the sweep removed the rows it
	// was minted from can keep writing until that credential expires, and completion is what
	// removes the fence that was refusing it. See config.defaultTenantPurgeTokenHoldSeconds.
	tokenHold time.Duration

	// now is time.Now, replaced in tests. The settle window is a comparison between two
	// clocks' worth of timestamps, so a test that cannot move time can only assert the
	// window by sleeping through it.
	now func() time.Time
	// tryLock runs fn under the pass's advisory lock if no peer holds it. A field so a test
	// on SQLite, which has no advisory lock, can drive RunOnce down the path where a peer
	// does — the path that refreshes this replica's gauges from the ledger.
	tryLock func(ctx context.Context, fn func() error) (bool, error)

	// inFlight and oldestAge are what an ALERT can be written against. See observe.
	inFlight  prometheus.Gauge
	oldestAge prometheus.Gauge

	// metrics say which store is holding a purge back and how long a purge took.
	metrics *metrics
}

// NewCoordinator builds the purge loop. interval is the tick period; settle is how long
// every store must stay clean, and tokenHold how old the purge must be, before the token
// is released.
func NewCoordinator(ms *core.Microservice, store *iam.Store, db *rdb.RdbManager,
	stores []Store, interval, settle, tokenHold time.Duration,
	callbacks core.LifecycleCallbacks) *Coordinator {
	c := &Coordinator{
		iam:       store,
		db:        db,
		stores:    stores,
		settle:    settle,
		tokenHold: tokenHold,
		now:       time.Now,
	}
	c.tryLock = func(ctx context.Context, fn func() error) (bool, error) {
		return db.TryAdvisoryLock(ctx, rdb.AdvisoryLockKey(coordinatorLockName), fn)
	}
	c.PeriodicTask = core.NewPeriodicTask(ms.FunctionalArea, "tenant-purge", interval,
		c.RunOnce, callbacks, ms.NewPeriodicTaskMetrics("tenant_purge"), core.WithImmediateFirstPass())
	c.inFlight = ms.NewGauge("tenant_purge_in_flight",
		"Tenant deletions currently open (a row in iam_tenants whose purge_state is purging)")
	c.oldestAge = ms.NewGauge("tenant_purge_oldest_age_seconds",
		"Age of the oldest open tenant deletion, measured from its cut; 0 when none are open")
	c.metrics = newMetrics(ms, tokenHold)
	return c
}

// observe publishes what the pass metrics structurally cannot say.
//
// 🔴 THE PASS METRICS MEASURE THE LOOP, NOT THE WORK, AND THAT IS THE GAP THIS FILLS. A
// tenant whose purge can never finish — a store that stays unclean forever — is visited on
// every pass, returns no error, and leaves the pass COMPLETE. So the last-success gauge
// stays green while the tenant's data is not erased, which is the one outcome that is a
// legal problem rather than an operational one. ErrPassSkipped was added so a replica
// declining the lock could not move that gauge; nothing did the equivalent for a tenant
// that is being visited and never finishing. This is that.
//
// 🔴 NO TENANT LABEL, AND THAT IS NOT A CARDINALITY DECISION. A series labelled by tenant
// token outlives the thing it describes: Prometheus keeps it for the retention period
// after the purge completes, so the metric would preserve — in a second datastore, outside
// every fence and sweep — exactly the identifier the purge exists to erase. The numbers
// here are deliberately anonymous; the admin GraphQL surface is where an operator asks
// WHICH tenant, under the caller's own authority and against live rows.
//
// It is called with the pass's own tenant list rather than issuing a second read, so the
// gauges cannot disagree with the work the pass then does.
func (c *Coordinator) observe(tenants []iam.Tenant) {
	c.inFlight.Set(float64(len(tenants)))

	// 🔴 SCAN FOR THE OLDEST; DO NOT TRUST THE FIRST ROW. TenantsPurging orders by
	// purge_epoch, so tenants[0] looks like the answer — but a NULL epoch sorts FIRST on
	// SQLite and LAST on Postgres, so on one of the two the first row can be a tenant with
	// no epoch at all. The tests run on SQLite and production runs on Postgres, which is
	// the arrangement where that difference is least likely to be noticed.
	var oldest time.Time
	for i := range tenants {
		epoch := tenants[i].PurgeEpoch
		if epoch == nil {
			continue
		}
		if oldest.IsZero() || epoch.Before(oldest) {
			oldest = *epoch
		}
	}
	if oldest.IsZero() {
		c.oldestAge.Set(0)
		return
	}
	c.oldestAge.Set(c.now().Sub(oldest).Seconds())
}

// RunOnce makes one pass over every purging tenant, if no peer replica is already doing
// so. Exported so a test drives the real pass rather than a reconstruction of it.
func (c *Coordinator) RunOnce(ctx context.Context) error {
	ran, err := c.tryLock(ctx, func() error {
		return c.pass(ctx)
	})
	if !ran && err == nil {
		// Report a skip, not success: otherwise the last-success timestamp would
		// keep advancing even while every replica declines the lock.
		c.observeLedger(ctx)
	}
	return rdb.SingletonResult(ran, err, coordinatorLockName)
}

// observeLedger refreshes this replica's gauges from the shared rows, on a tick where a
// peer holds the pass.
//
// 🔴 EVERY REPLICA EXPORTS THESE GAUGES AND THE ALERTS TAKE THE max ACROSS THEM, so a
// replica that stops passing must not keep exporting what its last pass saw. Without this,
// a replica that saw a store failing and then lost the lock to a peer for the length of a
// long pass (a large tenant's erase runs for minutes) would keep reading 1 after the peer
// saw the store recover, and TenantPurgeStoreFailing would page on a store that is fine.
// The same held for the oldest-age gauge: a replica that last passed while a deletion was
// open kept its age after a peer completed it.
//
// It reads the ledger the passing replica writes, so it classifies the same lines the same
// way (passTally.addLine). It sees the ledger as of the peer's last write rather than at a
// pass boundary, which is no less current than the peer's own gauge. A read that fails
// leaves the gauges as they were: a stale figure is the same failure as before this
// existed, and zeroing them would report every store clean on the strength of an error.
//
// System context for the same reason as pass: the rows it reads span every purging tenant,
// so there is no one tenant to scope them to. It only reads, and only counts what it reads.
func (c *Coordinator) observeLedger(ctx context.Context) {
	sys := core.WithSystemContext(ctx)
	tenants, err := c.iam.TenantsPurging(sys)
	if err != nil {
		log.Debug().Err(err).Msg("Could not refresh the tenant-purge gauges while a peer holds the pass")
		return
	}
	c.observe(tenants)

	ids := make([]uint, 0, len(tenants))
	for i := range tenants {
		if tenants[i].PurgeEpoch == nil {
			continue
		}
		rec, err := c.iam.PurgeRecordFor(sys, tenants[i].Token, *tenants[i].PurgeEpoch)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue // no pass has reached it yet: no store has said anything
		}
		if err != nil {
			log.Debug().Err(err).Msg("Could not refresh the tenant-purge gauges while a peer holds the pass")
			return
		}
		ids = append(ids, rec.ID)
	}
	byPurge, err := c.iam.PurgeStoresFor(sys, ids)
	if err != nil {
		log.Debug().Err(err).Msg("Could not refresh the tenant-purge gauges while a peer holds the pass")
		return
	}
	tally := newPassTally()
	for _, lines := range byPurge {
		for i := range lines {
			tally.addLine(&lines[i])
		}
	}
	c.metrics.publish(tally)
}

// pass sweeps every purging tenant once. One tenant's failure does not stop the others:
// a purge stuck on a store that is down must not hold up a purge that could finish.
func (c *Coordinator) pass(ctx context.Context) error {
	tenants, err := c.iam.TenantsPurging(core.WithSystemContext(ctx))
	if err != nil {
		return fmt.Errorf("listing purging tenants: %w", err)
	}
	// Published BEFORE the sweep, not after, so a pass that dies partway still leaves the
	// in-flight picture it read rather than the one from whenever it last got to the end.
	c.observe(tenants)

	tally := newPassTally()
	var visited, failed int
	var lastErr error
	for i := range tenants {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		visited++
		if err := c.purgeTenant(ctx, &tenants[i], tally); err != nil {
			c.metrics.failures.Inc()
			log.Error().Err(err).Str("tenant", tenants[i].Token).Msg("Tenant purge did not complete this pass")
			failed++
			lastErr = err
		}
	}
	// Published after the sweep from what the sweep saw, whole: every store x reason pair is
	// written, so a store that recovered reads 0. A pass cut short by cancellation returns
	// above without publishing, leaving the last complete picture rather than a partial one.
	c.metrics.publish(tally)
	return core.PassResult(visited, failed, lastErr)
}

// PurgeTenant runs one pass of one tenant's purge: every store erases, the ledger
// records what each reported, and the purge completes if everything has been clean for
// the settle window.
//
// 🔴 THE FIRST THING IT DOES IS THE INTERLOCK, AND THAT IS THIS FUNCTION'S MOST IMPORTANT
// LINE. core/tenantpurge.Sweep documents a precondition it deliberately cannot enforce —
// the token must already be in `purging` — because teaching the core package about
// iam_tenants would invert the layering for every other user of it. This is the caller
// that owes that guarantee, and it is not a formality: the sweep commits in ONE
// transaction, so a token that named a LIVE tenant would erase it completely and
// atomically, leaving no partial state for anyone to notice on the way past.
//
// Re-checking a row the query already filtered is deliberate. It makes the guarantee
// local to the code that depends on it, so it survives someone later calling this from
// somewhere that did not filter — which is exactly how the guarantee would otherwise be
// lost.
func (c *Coordinator) PurgeTenant(ctx context.Context, tenant *iam.Tenant) error {
	return c.purgeTenant(ctx, tenant, nil)
}

// purgeTenant is PurgeTenant reporting into the pass's tally, if it has one.
func (c *Coordinator) purgeTenant(ctx context.Context, tenant *iam.Tenant, tally *passTally) error {
	sys := core.WithSystemContext(ctx)

	// 🔴 AN EMPTY STORE SET COMPLETES INSTANTLY IF THIS IS NOT HERE, and it does so
	// through the most reassuring path in the function: no store reports anything unclean,
	// so every check below passes, and the settle window is measured from a zero-value
	// timestamp that is always long elapsed. The purge would release the token and record
	// an erasure having asked nobody. That is precisely the silence this design is built
	// to make impossible, arriving through the coordinator instead of through a store.
	if len(c.stores) == 0 {
		return fmt.Errorf("refusing to purge %q: no stores are registered, so nothing would be "+
			"asked and nothing erased — but the purge would complete and release the token",
			tenant.Token)
	}

	// 🔴 RE-READ THE ROW; DO NOT TRUST THE ONE THE PASS CARRIED IN. The struct was loaded
	// when the pass listed its work, and between then and here a peer replica can have
	// completed this purge and an operator can have created a NEW tenant at the reclaimed
	// token — at which point the token in hand names a live tenant and the struct still
	// says `purging`. That is not hypothetical: the advisory lock guarding a pass is a
	// session lease, so a replica that loses its lock connection keeps going while a peer
	// starts. Below, withOpenPurge also guards each operation against token reuse
	// after this read, including stores that can address data only by token.
	t, err := c.iam.TenantByToken(sys, tenant.Token)
	if err != nil {
		return fmt.Errorf("re-reading %q before purging it: %w", tenant.Token, err)
	}

	if t.PurgeState != iam.PurgePurging {
		return fmt.Errorf("refusing to purge %q: its lifecycle is %q, not %q — a sweep erases every "+
			"row bearing the token, in one transaction", t.Token, t.PurgeState, iam.PurgePurging)
	}
	if t.PurgeEpoch == nil {
		return fmt.Errorf("refusing to purge %q: it is purging with no epoch, so its deletion record "+
			"would have no identity and no fence could be bounded by it", t.Token)
	}
	epoch := *t.PurgeEpoch

	rec, err := c.iam.EnsurePurgeRecord(sys, t.Token, epoch)
	if err != nil {
		return fmt.Errorf("opening the deletion record for %q: %w", t.Token, err)
	}

	// 🔴 A PASS THAT ENDS BEFORE IT HAS RE-CHECKED EVERY STORE MUST NOT LEAVE A CLAIM STANDING.
	// The claim is only as fresh as the pass that confirmed it, and the early returns below
	// (a cancelled context, a failed ledger write, an unregistered store still incomplete)
	// are passes that confirmed nothing. Withdraw-only: this path can never make a claim.
	claimDecided := false
	defer func() {
		if !claimDecided {
			c.withdrawClaim(sys, rec, "the pass ended before every store was re-checked")
		}
	}()

	previous, err := c.iam.PurgeStores(sys, rec.ID)
	if err != nil {
		return fmt.Errorf("reading the ledger for %q: %w", t.Token, err)
	}
	cleanSince := cleanSinceByStore(previous)
	carried := rowsByStore(previous)

	// 🔴 A LEDGER LINE FOR A STORE NOBODY ASKS ABOUT ANY MORE STILL COUNTS. Completion
	// otherwise consults only the CURRENT store set, so de-registering a store — or
	// renaming one, which the ledger key makes the same event — silently drops its line
	// out of the decision while leaving it in the record. The purge then completes over a
	// line that says, in words, that the tenant's data is still somewhere. A deletion
	// record whose completion stamp sits above its own contradiction is worse than no
	// record.
	if orphan := unaskedIncompleteStore(previous, c.stores); orphan != "" {
		return fmt.Errorf("refusing to complete the purge of %q: the ledger carries an incomplete "+
			"line for store %q, which is no longer registered — either its data is still there or "+
			"the store was renamed, and both need answering before an erasure can be claimed",
			t.Token, orphan)
	}

	withOpenPurge := func(fn func(*iam.Store) error) error {
		return c.iam.InTransaction(sys, func(tx *iam.Store) error {
			if err := tx.LockOpenPurge(sys, rec); err != nil {
				return fmt.Errorf("locking open purge for %q at %v: %w", rec.Token, rec.Epoch, err)
			}
			return fn(tx)
		})
	}

	total := int64(0)
	// The lines this pass wrote, kept so the completion decision is made from them rather
	// than from a second read: Waiting below is the same function anything reporting purge
	// progress calls, so the coordinator and that surface cannot drift into two slightly
	// different readings of the same ledger.
	lines := make([]iam.TenantPurgeStore, 0, len(c.stores))
	for _, store := range c.stores {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		name := store.Name()
		// Commit the invalidation first. An external erase can succeed even if
		// saving its result fails. Only a recorded empty sweep may restore the
		// old timestamp, otherwise the next pass must start both windows anew.
		if cleanSince[name] != nil {
			if err := withOpenPurge(func(tx *iam.Store) error {
				return tx.RecordPurgeStore(sys, &iam.TenantPurgeStore{
					TenantPurgeID: rec.ID, Store: name, Rows: carried[name], AttemptedAt: c.now(),
				})
			}); err != nil {
				return fmt.Errorf("invalidating %q's clean result for %q: %w", name, t.Token, err)
			}
		}

		// 🔴 ROWS ACCUMULATE ACROSS PASSES; THEY ARE NOT THIS PASS'S FIGURE. An erasure is
		// idempotent by contract — the second call finds nothing and reports zero — and a
		// purge cannot complete on its first pass, because the settle window has not
		// elapsed. So a per-pass count is ZERO on every pass that could ever complete, and
		// the row count the deletion record cites as evidence would read 0 for every real
		// purge while every test using a fake that re-reports its rows looked healthy.
		var line *iam.TenantPurgeStore
		if err := withOpenPurge(func(tx *iam.Store) error {
			started := time.Now()
			line = c.eraseOne(ctx, store, t.Token, epoch, rec.ID, cleanSince[name])
			// Only this pass's progress counts towards the metric.
			c.metrics.recordErase(name, line.Rows, time.Since(started))
			tally.addLine(line)
			line.Rows += carried[name]
			return tx.RecordPurgeStore(sys, line)
		}); err != nil {
			return fmt.Errorf("sweeping and recording %q for %q: %w", name, t.Token, err)
		}
		total += line.Rows
		lines = append(lines, *line)
	}

	// One decision, shared. The second window is not a longer version of the first:
	// settling asks whether everything already admitted has finished arriving, the token
	// hold asks whether anything can still be admitted at all — and completion is what
	// re-opens that door, because removing the row makes every device-plane gate read the
	// token as an unknown tenant, which they treat as not deleted.
	p := Waiting(lines, epoch, c.now(), c.settle, c.tokenHold)
	// 🔴 THE ERASURE CLAIM FOLLOWS THE SAME DECISION, IN BOTH DIRECTIONS. It stands only once
	// every store is clean and the settle window has elapsed (the token hold is a separate,
	// later gate), and it is withdrawn the moment a store reports anything else. A claim that
	// could only be set would keep saying "erased" over a tenant whose data had come back.
	if err := c.syncErasureClaim(sys, rec, p, lines); err != nil {
		return err
	}
	claimDecided = true
	switch p.Awaiting {
	case WaitStores:
		return nil
	case WaitSettle:
		log.Info().Str("tenant", t.Token).Time("elapsesAt", *p.ElapsesAt).Dur("settle", c.settle).
			Msg("Tenant purge is clean, holding for the settle window")
		return nil
	case WaitTokenHold:
		log.Info().Str("tenant", t.Token).Time("elapsesAt", *p.ElapsesAt).Dur("tokenHold", c.tokenHold).
			Msg("Tenant purge is clean and settled, holding the token until no pre-deletion session can write")
		return nil
	}

	// 🔴 LIFT THE FENCES BEFORE RELEASING THE TOKEN, NOT AFTER. Completion is the act
	// that makes the token reusable, and every area's erasure fence refuses writes for
	// the token while it stands — so a token released ahead of the lift would belong to a
	// successor that could never write, with nothing missing anywhere to explain it. The
	// other order fails safely: a crash between the two leaves the fences down while the
	// token is still reserved, which is exactly the state the token hold has already
	// established is safe.
	//
	// A store that cannot lift its fence blocks the purge. It is not a partial success to
	// record: this pass has not established that the areas are reopenable, and the next
	// pass will try again with the token still held.
	if err := withOpenPurge(func(_ *iam.Store) error {
		return c.liftFences(ctx, t.Token)
	}); err != nil {
		return err
	}

	if err := c.iam.CompleteTenantPurge(sys, t, rec, total, c.now()); err != nil {
		return fmt.Errorf("completing the purge of %q: %w", t.Token, err)
	}
	c.recordCompletion(epoch, lines)
	log.Info().Str("tenant", t.Token).Time("epoch", epoch).Int64("rows", total).
		Msg("Tenant purge complete; token released")
	return nil
}

// erasureStands reports whether a purge's data is established gone: every ledger line clean
// and the settle window elapsed, which is Waiting having moved past its first two gates.
func erasureStands(p Progress, lines []iam.TenantPurgeStore) bool {
	if len(lines) == 0 {
		return false
	}
	return p.Awaiting == WaitTokenHold || p.Awaiting == WaitNone
}

func (c *Coordinator) syncErasureClaim(ctx context.Context, rec *iam.TenantPurge, p Progress,
	lines []iam.TenantPurgeStore) error {
	if !erasureStands(p, lines) {
		var notClean []string
		for _, l := range lines {
			if l.CleanSince == nil {
				notClean = append(notClean, l.Store)
			}
		}
		withdrew, err := c.iam.WithdrawPurgeErased(ctx, rec)
		if err != nil {
			return fmt.Errorf("withdrawing the erasure claim for %q: %w", rec.Token, err)
		}
		if withdrew {
			c.logClaim(rec, "withdrawn", "a storage system is not clean and settled", notClean)
		}
		return nil
	}
	made, err := c.iam.ConfirmPurgeErased(ctx, rec, c.now())
	if err != nil {
		return fmt.Errorf("recording the erasure claim for %q: %w", rec.Token, err)
	}
	if made {
		c.metrics.erased.Inc()
		c.logClaim(rec, "established", "every storage system is clean and has settled; the token is held until the hold elapses", nil)
	}
	return nil
}

// withdrawClaim is the early-exit path: withdraw-only, on a context that outlives a cancelled
// pass, and never fatal (the pass is already returning something more important).
func (c *Coordinator) withdrawClaim(sys context.Context, rec *iam.TenantPurge, why string) {
	// The pass context carries the already-sanctioned system scope; only its cancellation is shed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(sys), 10*time.Second)
	defer cancel()
	withdrew, err := c.iam.WithdrawPurgeErased(ctx, rec)
	if err != nil {
		log.Error().Err(err).Str("tenant", rec.Token).Msg("Could not withdraw a tenant erasure claim after an early exit")
		return
	}
	if withdrew {
		c.logClaim(rec, "withdrawn", why, nil)
	}
}

// logClaim records which way the claim moved. The direction is a field of its own so the logs
// (with the audit journal's update of the deletion record) tell a claim from a withdrawal.
func (c *Coordinator) logClaim(rec *iam.TenantPurge, direction, why string, stores []string) {
	ev := log.Info()
	msg := "Tenant erasure claim established"
	if direction == "withdrawn" {
		ev, msg = log.Warn(), "Tenant erasure claim withdrawn"
	}
	ev.Str("tenant", rec.Token).Time("epoch", rec.Epoch).Str("erasure_claim", direction).
		Strs("not_clean_stores", stores).Str("reason", why).Msg(msg)
}

// recordCompletion observes the two durations of a finished deletion. Called once, after
// CompleteTenantPurge committed, so a deletion that failed to complete is not counted.
func (c *Coordinator) recordCompletion(epoch time.Time, lines []iam.TenantPurgeStore) {
	now := c.now()
	c.metrics.completed.Inc()
	c.metrics.duration.WithLabelValues().Observe(now.Sub(epoch).Seconds())
	var lastClean time.Time
	for i := range lines {
		if lines[i].CleanSince != nil && lines[i].CleanSince.After(lastClean) {
			lastClean = *lines[i].CleanSince
		}
	}
	if !lastClean.IsZero() {
		c.metrics.clean.Observe(lastClean.Sub(epoch).Seconds())
	}
}

// liftFences lifts every erasure fence a store planted, so a successor tenant at the
// released token can write. Stores that plant no fence are not asked.
func (c *Coordinator) liftFences(ctx context.Context, tenant string) error {
	for _, store := range c.stores {
		lifter, ok := store.(FenceLifter)
		if !ok {
			continue
		}
		if err := lifter.LiftFence(ctx, tenant, c.now()); err != nil {
			return fmt.Errorf("refusing to complete the purge of %q: %s could not lift its "+
				"erasure fence, and releasing the token behind a standing fence would leave the "+
				"successor unable to write with nothing missing to say why: %w",
				tenant, store.Name(), err)
		}
	}
	return nil
}

// eraseOne runs one store and builds its ledger line, carrying the clean-since timestamp
// forward or clearing it.
//
// A store that errors keeps its rows from the previous line at zero rather than
// inventing a number, and loses its clean-since: an error means the pass could not
// establish that the store is clean, which is not the same as knowing it is dirty but
// has to be treated the same way, because completion is a claim and an unestablished
// claim cannot support one.
func (c *Coordinator) eraseOne(ctx context.Context, store Store, tenant string, epoch time.Time,
	recordID uint, wasCleanSince *time.Time) *iam.TenantPurgeStore {
	at := c.now()
	line := &iam.TenantPurgeStore{
		TenantPurgeID: recordID,
		Store:         store.Name(),
		AttemptedAt:   at,
	}

	outcome, err := store.Erase(ctx, tenant, epoch)
	line.Rows = outcome.Rows
	line.Deferred = outcome.Reason()
	// Set BEFORE the two early returns below, so a store that also errors or defers still
	// records what it skipped. The note is not a property of a clean pass — it is a
	// property of the pass, and a reader deciding whether an erasure claim holds needs it
	// most in exactly the passes that did not go smoothly.
	line.Note = outcome.Note()
	if err != nil {
		line.Failure = err.Error()
		log.Warn().Err(err).Str("tenant", tenant).Str("store", store.Name()).
			Msg("Tenant purge store did not report clean")
		return line
	}
	if !outcome.Clean() {
		return line
	}

	line.Complete = true
	// 🔴 A PASS THAT DELETED ROWS RESTARTS THE SETTLE WINDOW, however clean it ended.
	//
	// Clean() means "nothing deferred", not "found nothing" — a store that swept 200k rows
	// and then read back none is clean by that definition. Carrying an older clean-since
	// through such a pass would measure the window from a moment the store demonstrably
	// still held the tenant's data, which is the opposite of what settling is for: the
	// window exists to establish that everything already admitted has stopped arriving,
	// and rows arriving IS the evidence it has not.
	//
	// It matters more now that a store's clean verdict can legitimately flip back. The
	// telemetry store reports clean over a database that does not exist yet; when the
	// cluster is restored underneath it, the next pass finds real rows to erase. Without
	// this, that pass could complete on a window measured from before the data existed.
	//
	// 🔴 AND THE NEW CLEAN-SINCE IS WHEN THIS PASS FINISHED, NOT WHEN IT STARTED. The rows a
	// pass erases are there until its sweep commits, which for a large tenant can be long
	// after the pass began; among them are the credential rows a device's broker
	// credential is minted from, and the token hold is measured from this timestamp
	// (Waiting). Dating it from the start of the pass would let the hold begin before the
	// last credential could have been minted.
	if outcome.Rows > 0 || wasCleanSince == nil {
		done := c.now()
		line.CleanSince = &done
	} else {
		line.CleanSince = wasCleanSince
	}
	return line
}

// cleanSinceByStore indexes the previous pass's clean-since timestamps by store name, so
// a store that has been clean all along keeps its original timestamp instead of restarting
// the settle window on every pass.
func cleanSinceByStore(lines []iam.TenantPurgeStore) map[string]*time.Time {
	out := make(map[string]*time.Time, len(lines))
	for i := range lines {
		if lines[i].Complete && lines[i].CleanSince != nil {
			out[lines[i].Store] = lines[i].CleanSince
		}
	}
	return out
}

// rowsByStore indexes what each store has erased so far, so the running total survives the
// passes on which there is nothing left to delete.
func rowsByStore(lines []iam.TenantPurgeStore) map[string]int64 {
	out := make(map[string]int64, len(lines))
	for i := range lines {
		out[lines[i].Store] = lines[i].Rows
	}
	return out
}

// unaskedIncompleteStore returns the name of a ledger line that is not complete and whose
// store is no longer in the set being asked, or "" if there is none.
func unaskedIncompleteStore(lines []iam.TenantPurgeStore, stores []Store) string {
	asked := make(map[string]bool, len(stores))
	for _, s := range stores {
		asked[s.Name()] = true
	}
	for i := range lines {
		if !lines[i].Complete && !asked[lines[i].Store] {
			return lines[i].Store
		}
	}
	return ""
}
