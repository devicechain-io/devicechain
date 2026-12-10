// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationReplayQuotaIssueSerializesWithHolderFence(t *testing.T) {
	const instance = "itquotafence"
	a, b := NewApi(newPostgresManager(t, instance)), NewApi(newPostgresManager(t, instance))
	tenant := fmt.Sprintf("quota-fence-%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), tenant), 10*time.Second)
	defer cancel()
	req := ReplayQuotaIssue{RequestID: "issue", Holder: tenant + "/1", Scope: "mqtt", Tokens: 10}

	// Suspend the issue after its fence read and before its reservation insert. A fencing
	// transaction must wait for that issue to finish before it can return to its cleanup.
	inserting := make(chan struct{})
	release := make(chan struct{})
	var resume sync.Once
	defer resume.Do(func() { close(release) })
	require.NoError(t, a.RDB.Database.Callback().Create().Before("gorm:create").
		Register("test:pause-grant", func(tx *gorm.DB) {
			if tx.Statement.Schema != nil && tx.Statement.Schema.ModelType == reflect.TypeFor[ReplayQuotaReservation]() {
				close(inserting)
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
		}))
	issued := make(chan error, 1)
	go func() {
		_, err := a.IssueReplayQuota(ctx, quotaRigCeiling, req)
		issued <- err
	}()
	select {
	case <-inserting:
	case err := <-issued:
		t.Fatalf("issue finished before the insert: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	probe, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	err := b.FenceReplayQuotaHolder(probe, req.Holder)
	stop()
	require.Error(t, err, "the fence must not commit while the issue can still create a grant")
	resume.Do(func() { close(release) })
	require.NoError(t, <-issued)
	require.NoError(t, b.FenceReplayQuotaHolder(ctx, req.Holder))
	open, err := b.OpenReplayQuotaReservations(ctx, req.Holder)
	require.NoError(t, err)
	require.Len(t, open, 1)
	require.NoError(t, b.CloseFencedReplayQuota(ctx, quotaRigCeiling, open[0].ID))
	req.RequestID = "later"
	_, err = a.IssueReplayQuota(ctx, quotaRigCeiling, req)
	require.ErrorIs(t, err, ErrReplayQuotaHolderFenced)
	require.Zero(t, quotaAccount(t, b, ctx).Reserved)
}

func TestIntegrationReplayClaimDoesNotOverwriteConcurrentSettlement(t *testing.T) {
	const instance = "itreplayclaimsettle"
	a, b := NewApi(newPostgresManager(t, instance)), NewApi(newPostgresManager(t, instance))
	tenant := fmt.Sprintf("claim-settle-%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), tenant), 10*time.Second)
	defer cancel()
	job, err := a.SubmitReplay(ctx, ReplayJob{RequestID: "race", Actor: "operator"}, []ReplayItem{
		{FailureID: "failure", Status: ReplayPending},
	})
	require.NoError(t, err)
	require.NoError(t, a.RDB.Database.Callback().Update().Before("gorm:update").
		Register("test:settle-before-claim-update", func(tx *gorm.DB) {
			if tx.Statement.Schema == nil || tx.Statement.Schema.ModelType != reflect.TypeFor[ReplayItem]() {
				return
			}
			err := b.PersistInTx(ctx, func(other *gorm.DB) error {
				won, err := SettleReplayItem(ctx, other, ReplayItem{JobID: job, Status: ReplayReplayed})
				if err == nil && !won {
					return errors.New("fixture did not settle the pending generation")
				}
				return err
			})
			if err != nil {
				_ = tx.AddError(err)
			}
		}))
	claimed, _, err := a.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.Nil(t, claimed)
	_, outcomes, err := b.ReplayStatus(ctx, job)
	require.NoError(t, err)
	require.Len(t, outcomes, 1)
	require.Equal(t, ReplayReplayed, outcomes[0].Status)
	require.Zero(t, outcomes[0].Generation)
}

func TestIntegrationReplayQuotaSettlementAndPurgeUseSameLockOrder(t *testing.T) {
	const instance = "itquotapurge"
	replay, purger := NewApi(newPostgresManager(t, instance)), NewApi(newPostgresManager(t, instance))
	tenant := fmt.Sprintf("quota-purge-%d", time.Now().UnixNano())
	deadline, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ctx := core.WithTenant(deadline, tenant)
	sys := core.WithSystemContext(deadline)
	plan, err := tenantpurge.Classify(sys, purger.RDB.Database)
	require.NoError(t, err, "classify tenant purge tables")
	job, err := replay.SubmitReplay(ctx, ReplayJob{RequestID: "purge", Actor: "operator"}, []ReplayItem{
		{FailureID: "failure", Status: ReplayPending},
	})
	require.NoError(t, err, "seed pending replay")
	require.NoError(t, replay.PersistInTx(ctx, func(tx *gorm.DB) error {
		_, err := DebitLiveQuota(ctx, tx, quotaRigCeiling, 0)
		return err
	}), "commit quota account before testing its row lock")

	atAccount := make(chan struct{})
	require.NoError(t, purger.RDB.Database.Callback().Raw().Before("gorm:raw").Register("test:purge-at-account", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), `DELETE FROM "event-management"."replay_quota_accounts"`) {
			close(atAccount)
		}
	}))
	swept := make(chan error, 1)
	err = replay.PersistInTx(ctx, func(tx *gorm.DB) error {
		allowed, err := DebitReplayQuota(ctx, tx, quotaRigCeiling, 1)
		if err != nil || !allowed {
			return fmt.Errorf("debit replay and hold quota account: allowed=%t, error=%v", allowed, err)
		}
		go func() {
			_, err := tenantpurge.Sweep(sys, purger.RDB.Database, plan, tenant, time.Now().UTC(), nil)
			swept <- err
		}()
		select {
		case <-atAccount:
		case err := <-swept:
			return fmt.Errorf("purge finished before reaching locked quota account: %v", err)
		case <-deadline.Done():
			return fmt.Errorf("wait for purge at quota account: %w", deadline.Err())
		}
		if err := tx.Exec("SET LOCAL lock_timeout = '1s'").Error; err != nil {
			return err
		}
		won, err := SettleReplayItem(ctx, tx, ReplayItem{JobID: job, Status: ReplayReplayed})
		if err != nil || !won {
			return fmt.Errorf("settle replay while purge waits on account: settled=%t, error=%v", won, err)
		}
		return nil
	})
	require.NoError(t, err, "commit replay while sweep waits")
	select {
	case err := <-swept:
		require.NoError(t, err, "finish purge after replay releases quota account")
	case <-deadline.Done():
		t.Fatalf("wait for purge after replay commit: %v", deadline.Err())
	}
}

// The 100 readings/s first-sample case: one tenant, R = 100/s and B = 100.
var quotaRigCeiling = ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}

// The rig runs on ONE clock, advanced by hand: the store clock the limiter refills on. It also
// drives the local lease clock and stamps every admission. In each tick every actor takes its
// step concurrently, on two replicas over a real store, and the clock moves only once all of them
// have finished. Admissions are therefore measured on exactly the time base on which the limiter
// promises B + R × elapsed, and the scenario (who holds what, when, and which settlements are
// lost) is the same however slow the runner or the store is.
const (
	// A tick earns R × 25 ms = 2.5 tokens: fractional, so a refill that rounded earned credit
	// up to a whole token would admit more than the bound and be seen.
	quotaRigTick   = 25 * time.Millisecond
	quotaRigBusy   = 60                     // ticks: live holders and replay workers saturate the quota
	quotaRigQuiet  = 60                     // ticks: nobody spends, so the free tokens refill to their cap
	quotaRigBurst  = 40                     // ticks: everyone spends at once, and the idle peer wakes
	quotaRigTimer  = 400 * time.Millisecond // the age at which a timer-only reclaim would act
	quotaRigIdle   = 50                     // the idle peer's grant
	quotaRigChunk  = 10                     // an active holder's grant
	quotaRigReplay = 4                      // replay workers

	// quotaRigEpsilon absorbs float rounding in R × elapsed and nothing else: both sides of
	// the bound are read on the same clock, so there is no recording latency to allow for.
	quotaRigEpsilon = 1e-6
)

// quotaRigPhase names the phase a tick belongs to. The tick after the burst is "done": every
// holder releases what it still holds.
func quotaRigPhase(tick int) string {
	switch {
	case tick < quotaRigBusy:
		return "busy"
	case tick < quotaRigBusy+quotaRigQuiet:
		return "quiet"
	case tick < quotaRigBusy+quotaRigQuiet+quotaRigBurst:
		return "burst"
	default:
		return "done"
	}
}

// quotaRigClock is the rig's single clock.
type quotaRigClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *quotaRigClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *quotaRigClock) set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// install makes this clock the store clock and the lease clock for the rest of the test.
func (c *quotaRigClock) install(t *testing.T) {
	store, lease := replayQuotaClock, localCreditClock
	replayQuotaClock = func(*gorm.DB) (time.Time, error) { return c.Now(), nil }
	localCreditClock = c.Now
	t.Cleanup(func() { replayQuotaClock, localCreditClock = store, lease })
}

// quotaReclaim is how the rig's reaper tries to recover a reservation it has not heard from.
type quotaReclaim func(ctx context.Context, api *Api, r ReplayQuotaReservation) error

// fencedReclaim is the production rule: only a fenced holder's reservation closes.
func fencedReclaim(ctx context.Context, api *Api, r ReplayQuotaReservation) error {
	return api.CloseFencedReplayQuota(ctx, quotaRigCeiling, r.ID)
}

// timerReclaim is the NEGATIVE CONTROL: it closes a reservation because it is old, which is
// exactly what the design forbids. The rig must catch it.
func timerReclaim(ctx context.Context, api *Api, r ReplayQuotaReservation) error {
	return api.PersistInTx(ctx, func(tx *gorm.DB) error {
		account, now, err := lockReplayQuota(ctx, tx, quotaRigCeiling)
		if err != nil {
			return err
		}
		var current ReplayQuotaReservation
		if err := tx.WithContext(ctx).Where("tenant_id = ? AND id = ?", r.TenantId, r.ID).Take(&current).Error; err != nil {
			return err
		}
		if current.State != ReplayQuotaOpen {
			return nil
		}
		return closeReservationLocked(ctx, tx, account, current, "TIMER", nil, now)
	})
}

type admissionLog struct {
	mu    sync.Mutex
	times []time.Time
}

func (l *admissionLog) add(at time.Time, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for range n {
		l.times = append(l.times, at)
	}
}

func (l *admissionLog) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.times)
}

// worstExcess checks every interval between two admissions: admissions inside it must not
// exceed B + R × its length on the store clock. It returns the largest excess found and where.
func (l *admissionLog) worstExcess(c ReplayQuotaCeiling) (float64, string) {
	l.mu.Lock()
	times := slices.Clone(l.times)
	l.mu.Unlock()
	slices.SortFunc(times, func(a, b time.Time) int { return a.Compare(b) })
	worst, where := -1e18, ""
	for i := range times {
		for j := i; j < len(times); j++ {
			span := times[j].Sub(times[i]).Seconds()
			excess := float64(j-i+1) - (float64(c.Burst) + c.RatePerSecond*span)
			if excess > worst {
				worst = excess
				where = fmt.Sprintf("%d admissions in %.3fs of store time from %s", j-i+1, span, times[i].Format("15:04:05.000"))
			}
		}
	}
	return worst, where
}

type quotaRig struct {
	ctx      context.Context
	replicas []*Api
	clock    quotaRigClock
	log      admissionLog
	requests atomic.Int64
	items    atomic.Int64
	settled  atomic.Int64
	lost     atomic.Int64
	jobID    string
	tenant   string
}

// holder names a process incarnation; fences are instance-wide, so each run uses its own.
func (r *quotaRig) holder(name string) string { return r.tenant + ":" + name }

func (r *quotaRig) api(i int) *Api { return r.replicas[i%len(r.replicas)] }

// issue asks for a grant and, every third time, sends the same request again as a client
// retrying an ambiguous reply would. Both answers must name the same reservation.
func (r *quotaRig) issue(replica int, holder *LocalCreditHolder, tokens int64) (*LocalCredits, error) {
	req := holder.Request(r.ctx, "mqtt", tokens)
	request := r.requests.Add(1)
	first, err := r.api(replica).IssueReplayQuota(r.ctx, quotaRigCeiling, req)
	if err != nil {
		holder.CancelRequest(req)
		return nil, err
	}
	if request%3 == 0 {
		again, err := r.api(replica+1).IssueReplayQuota(r.ctx, quotaRigCeiling, req)
		if err != nil {
			return nil, err
		}
		if again.ID != first.ID || again.Tokens != first.Tokens {
			return nil, fmt.Errorf("duplicate grant: %s/%d then %s/%d", first.ID, first.Tokens, again.ID, again.Tokens)
		}
		if holder.Accept(again) != holder.Accept(first) {
			return nil, errors.New("duplicate replies installed separate credit counters")
		}
	}
	return holder.Accept(first), nil
}

// release stops spending and closes; every other close is sent twice, as after a lost reply.
func (r *quotaRig) release(replica int, holder string, c *LocalCredits) error {
	spent := c.Stop()
	if err := r.api(replica).CloseReplayQuota(r.ctx, quotaRigCeiling, holder, c.Reservation.ID, spent); err != nil {
		return err
	}
	if spent%2 == 0 {
		return r.api(replica+1).CloseReplayQuota(r.ctx, quotaRigCeiling, holder, c.Reservation.ID, spent)
	}
	return nil
}

// quotaLive is one ingest process. It restarts once in the quiet phase while holding a grant:
// gracefully when its id is even, closing what it holds, and by crashing when it is odd,
// abandoning its grant. A crashed incarnation is fenced once the rig knows it can no longer
// publish.
type quotaLive struct {
	id, incarnation int
	holder          string
	local           *LocalCreditHolder
	credits         *LocalCredits
	restarted       bool
}

func (r *quotaRig) newLive(id int) *quotaLive {
	h := &quotaLive{id: id, incarnation: 1, holder: r.holder(fmt.Sprintf("live-%d/1", id))}
	h.local = NewLocalCreditHolder(r.api(id), h.holder)
	return h
}

// take makes sure the holder has a grant with credit left, releasing a spent one first. It
// reports false when the quota is exhausted.
func (r *quotaRig) take(h *quotaLive) (bool, error) {
	if h.credits != nil && h.credits.Remaining() > 0 {
		return true, nil
	}
	if h.credits != nil {
		if err := r.release(h.id, h.holder, h.credits); err != nil {
			return false, err
		}
		h.credits = nil
	}
	next, err := r.issue(h.id, h.local, quotaRigChunk)
	if errors.Is(err, ErrReplayQuotaExhausted) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if next.Remaining() < 1 {
		return false, fmt.Errorf("%s: an open grant of %d installed no credit", h.holder, next.Reservation.Tokens)
	}
	h.credits = next
	return true, nil
}

func (r *quotaRig) liveStep(h *quotaLive, tick int, fences chan<- string) error {
	switch quotaRigPhase(tick) {
	case "done":
		if h.credits == nil {
			return nil
		}
		err := r.release(h.id, h.holder, h.credits)
		h.credits = nil
		return err
	case "quiet":
		// An idle process keeps what it holds, but each restarts once while holding a grant.
		if h.restarted {
			return nil
		}
		if ok, err := r.take(h); !ok || err != nil {
			return err
		}
		if h.id%2 == 0 {
			// Graceful rollout restart.
			if err := r.release(h.id, h.holder, h.credits); err != nil {
				return err
			}
			h.local.Fence()
		} else {
			// Crash: the grant is abandoned unspent and the identity is fenced later.
			h.local.Fence()
			select {
			case fences <- h.holder:
			default:
				return errors.New("crashed-holder fence queue is full")
			}
		}
		h.credits, h.restarted = nil, true
		h.incarnation++
		h.holder = r.holder(fmt.Sprintf("live-%d/%d", h.id, h.incarnation))
		h.local = NewLocalCreditHolder(r.api(h.id), h.holder)
		return nil
	}
	// Busy: three holders at 25/s each leave room for replay. Burst: up to a grant per tick.
	readings := quotaRigChunk
	if quotaRigPhase(tick) == "busy" {
		if (tick+h.id)%2 != 0 {
			return nil
		}
		readings = 1
	}
	now := r.clock.Now()
	for range readings {
		if ok, err := r.take(h); !ok || err != nil {
			return err
		}
		if !h.credits.Spend(r.ctx, "mqtt", 1) {
			return fmt.Errorf("%s: a grant with %d left refused a spend", h.holder, h.credits.Remaining())
		}
		r.log.add(now, 1)
	}
	return nil
}

// quotaReplay is one replay worker. It debits in the transaction that settles its claim. In
// every tick two of the four workers, alternating, are chosen to lose their settlement to
// another worker if they are admitted, and their debits must roll back with it. The burst's
// first tick admits all four (see runQuotaRig), so both outcomes always happen.
type quotaReplay struct {
	id, attempts int
}

func (r *quotaRig) replayStep(w *quotaReplay, tick int) error {
	if p := quotaRigPhase(tick); p != "busy" && p != "burst" {
		return nil
	}
	charge := 1 + w.attempts%2
	w.attempts++
	lose := (tick+w.id)%2 == 1
	position := int(r.items.Add(1))
	var admittedAt time.Time
	errLost := errors.New("claim settlement lost")
	err := r.api(w.id).PersistInTx(r.ctx, func(tx *gorm.DB) error {
		ok, err := DebitReplayQuota(r.ctx, tx, quotaRigCeiling, charge)
		if err != nil || !ok {
			return err
		}
		at, err := readReplayDebitTime(r.ctx, tx)
		if err != nil {
			return fmt.Errorf("record replay debit time: %w", err)
		}
		item := ReplayItem{JobID: r.jobID, Position: position, Generation: 1, Status: ReplayReplayed, DetailCode: "COMMITTED"}
		if lose {
			item.Generation = 2
		}
		won, err := SettleReplayItem(r.ctx, tx, item)
		if err != nil {
			return err
		}
		if !won {
			return errLost
		}
		admittedAt = at
		return nil
	})
	if errors.Is(err, errLost) {
		r.lost.Add(1)
		return nil
	}
	if err != nil {
		return err
	}
	if !admittedAt.IsZero() {
		if now := r.clock.Now(); !admittedAt.Equal(now) {
			return fmt.Errorf("replay debit recorded at %s on a store clock reading %s", admittedAt, now)
		}
		r.settled.Add(1)
		r.log.add(admittedAt, charge)
	}
	return nil
}

// quotaRigResult is what one run of the rig measured.
type quotaRigResult struct {
	admissions, settled, lost int64
	fencedCloses              int64
	worst                     float64
	where                     string
}

func (s quotaRigResult) String() string {
	return fmt.Sprintf("%d admissions (%d replay settlements, %d lost, %d fenced closes); worst interval: %s, excess %.6f over B + R×elapsed",
		s.admissions, s.settled, s.lost, s.fencedCloses, s.where, s.worst)
}

// quotaRigOptions vary the store under the rig without changing its scenario.
type quotaRigOptions struct {
	// readDelay is added before every read either replica sends (gorm's query, raw and row
	// paths), as a slow or contended store would add it.
	readDelay time.Duration
}

func runQuotaRig(t *testing.T, reclaim quotaReclaim, opts quotaRigOptions) quotaRigResult {
	t.Helper()
	instance := "itquotarig"
	replicas := []*Api{NewApi(newPostgresManager(t, instance)), NewApi(newPostgresManager(t, instance))}
	if opts.readDelay > 0 {
		for i, api := range replicas {
			pause := func(*gorm.DB) { time.Sleep(opts.readDelay) }
			require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:slow-store-query", pause), "replica %d", i)
			require.NoError(t, api.RDB.Database.Callback().Raw().Before("gorm:raw").Register("test:slow-store-raw", pause), "replica %d", i)
			require.NoError(t, api.RDB.Database.Callback().Row().Before("gorm:row").Register("test:slow-store-row", pause), "replica %d", i)
		}
	}
	tenant := fmt.Sprintf("quota-%d", time.Now().UnixNano())
	// A wall-clock bound for a hung store only: nothing in the scenario reads wall time.
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), tenant), 3*time.Minute)
	defer cancel()
	rig := &quotaRig{ctx: ctx, replicas: replicas, jobID: fmt.Sprintf("rig%d", time.Now().UnixNano()%1e12), tenant: tenant}
	start := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	rig.clock.set(start)
	rig.clock.install(t)

	// Enough pending items for every replay attempt the rig can make.
	require.NoError(t, replicas[0].PersistInTx(rig.ctx, func(tx *gorm.DB) error {
		if err := tx.Create(&ReplayJob{ID: rig.jobID, RequestID: "rig", Selectors: "rig", Actor: "rig", CreatedAt: time.Now()}).Error; err != nil {
			return err
		}
		items := make([]ReplayItem, quotaRigReplay*(quotaRigBusy+quotaRigQuiet+quotaRigBurst+1))
		for i := range items {
			items[i] = ReplayItem{JobID: rig.jobID, Position: i + 1, FailureID: "f", Status: ReplayPending, Generation: 1, ClaimUntil: time.Now()}
		}
		return tx.CreateInBatches(items, 1000).Error
	}), "seed pending replay items")

	// The idle peer takes its grant first, then says nothing until the burst; the missing peer
	// takes one and is never heard from again.
	idleHolder := NewLocalCreditHolder(replicas[0], rig.holder("idle-peer/1"))
	idle, err := rig.issue(0, idleHolder, quotaRigIdle)
	require.NoError(t, err, "issue idle peer's grant")
	require.EqualValues(t, quotaRigIdle, idle.Reservation.Tokens)
	missing := rig.holder("missing-peer/1")
	missingHolder := NewLocalCreditHolder(replicas[1], missing)
	_, err = rig.issue(1, missingHolder, quotaRigChunk)
	require.NoError(t, err, "issue missing peer's grant")

	live := make([]*quotaLive, 3)
	for i := range live {
		live[i] = rig.newLive(i)
	}
	workers := make([]*quotaReplay, quotaRigReplay)
	for i := range workers {
		workers[i] = &quotaReplay{id: i}
	}
	fences := make(chan string, len(live))
	var idleSpent int64
	actors := []func(tick int) error{
		func(tick int) error {
			// During the quiet phase the ledger advances in small steps, so the burst spends
			// what a quiet interval refilled.
			if quotaRigPhase(tick) != "quiet" {
				return nil
			}
			return replicas[0].PersistInTx(rig.ctx, func(tx *gorm.DB) error {
				_, err := DebitLiveQuota(rig.ctx, tx, quotaRigCeiling, 0)
				return err
			})
		},
		func(tick int) error {
			// Delayed traffic: the idle peer wakes in the burst and spends everything it holds.
			if tick != quotaRigBusy+quotaRigQuiet {
				return nil
			}
			now := rig.clock.Now()
			for idle.Spend(rig.ctx, "mqtt", 1) {
				idleSpent++
				rig.log.add(now, 1)
			}
			return rig.release(0, rig.holder("idle-peer/1"), idle)
		},
		func(tick int) error {
			// The reaper: every reservation older than the timer is a candidate. The platform
			// fences the missing peer and crashed incarnations once it knows they are gone.
			if tick == quotaRigBusy/2 {
				missingHolder.Fence()
				if err := replicas[1].FenceReplayQuotaHolder(rig.ctx, missing); err != nil {
					return err
				}
			}
			for drained := false; !drained; {
				select {
				case holder := <-fences:
					if err := replicas[0].FenceReplayQuotaHolder(rig.ctx, holder); err != nil {
						return err
					}
				default:
					drained = true
				}
			}
			var open []ReplayQuotaReservation
			if err := replicas[0].RDB.DB(rig.ctx).Where("state = ? AND created_at < ?",
				ReplayQuotaOpen, rig.clock.Now().Add(-quotaRigTimer)).Find(&open).Error; err != nil {
				return err
			}
			for _, r := range open {
				if err := reclaim(rig.ctx, replicas[1], r); err != nil && !errors.Is(err, ErrReplayQuotaNotFenced) {
					return err
				}
			}
			return nil
		},
	}
	for _, h := range live {
		actors = append(actors, func(tick int) error { return rig.liveStep(h, tick, fences) })
	}
	for _, w := range workers {
		actors = append(actors, func(tick int) error { return rig.replayStep(w, tick) })
	}

	wall := time.Now()
	last := quotaRigBusy + quotaRigQuiet + quotaRigBurst
	for tick := 0; tick <= last; tick++ {
		rig.clock.set(start.Add(time.Duration(tick) * quotaRigTick))
		var group sync.WaitGroup
		errs := make(chan error, len(actors))
		for i, step := range actors {
			group.Go(func() {
				if err := step(tick); err != nil {
					errs <- fmt.Errorf("actor %d: %w", i, err)
				}
			})
		}
		group.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err, "tick %d (%s)", tick, quotaRigPhase(tick))
		}
	}
	t.Logf("%d ticks of %s store time took %s of wall time", last+1, quotaRigTick, time.Since(wall))

	// The ledger agrees with itself: E is exactly what open reservations hold, F + E ≤ B, and
	// every holder has released or been fenced and reaped by the end.
	account, err := replicas[0].ReplayQuota(rig.ctx)
	require.NoError(t, err)
	var open int64
	require.NoError(t, replicas[0].RDB.DB(rig.ctx).Model(&ReplayQuotaReservation{}).Where("state = ?", ReplayQuotaOpen).
		Select("COALESCE(sum(tokens), 0)").Scan(&open).Error)
	require.Equal(t, open, account.Reserved)
	require.Zero(t, account.Reserved, "every reservation is closed by the end")
	require.LessOrEqual(t, account.Free+float64(account.Reserved), float64(quotaRigCeiling.Burst)+quotaRigEpsilon)

	// The scenario happened as written, whatever the runner's speed: replay both committed and
	// lost settlements, and the idle peer spent its whole grant in the burst. Both settlement
	// outcomes are certain: when the burst starts F is B − E = 50 (the idle grant is E), the
	// three live holders take at most 30 of it, and four replay debits of at most 2 each still
	// leave the 10-token live reserve, so every worker is admitted in that tick and two of them
	// are chosen to lose.
	var settled int64
	require.NoError(t, replicas[0].RDB.DB(rig.ctx).Model(&ReplayItem{}).Where("job_id = ? AND status = ?", rig.jobID, ReplayReplayed).
		Count(&settled).Error)
	require.Equal(t, rig.settled.Load(), settled, "the store holds exactly the settlements the rig counted")
	require.Positive(t, rig.lost.Load(), "no replay settlement was lost")
	require.Positive(t, settled, "no replay settlement committed")
	require.EqualValues(t, quotaRigIdle, idleSpent, "the idle peer spent its whole grant in the burst")

	var fencedCloses int64
	require.NoError(t, replicas[0].RDB.DB(rig.ctx).Model(&ReplayQuotaReservation{}).Where("close_reason = ?", ReplayQuotaFenced).
		Count(&fencedCloses).Error)
	worst, where := rig.log.worstExcess(quotaRigCeiling)
	result := quotaRigResult{admissions: int64(rig.log.len()), settled: settled, lost: rig.lost.Load(),
		fencedCloses: fencedCloses, worst: worst, where: where}
	// The rig did real work: it ran near the bound, not far under it.
	require.Greater(t, result.admissions, int64(quotaRigCeiling.RatePerSecond*(quotaRigBusy+quotaRigBurst)*quotaRigTick.Seconds()/2), "%s", result)
	return result
}

// Concurrent live grants and replay workers across two replicas, with rollout restarts, a
// crash, an idle peer, a missing peer and delayed traffic, never admit more than
// B + R × elapsed over any interval of store time.
//
// DC_IT_REPLAY_QUOTA_TIMER_RECLAIM=1 swaps in the timer-only reclaim, and this test must then
// fail: that is the negative control, run by hand. TestIntegrationReplayQuotaTimerReclaimIsCaught
// keeps it running in CI.
func TestIntegrationReplayQuotaBoundsLiveAndReplayAdmissions(t *testing.T) {
	reclaim, timer := quotaReclaim(fencedReclaim), os.Getenv("DC_IT_REPLAY_QUOTA_TIMER_RECLAIM") == "1"
	if timer {
		t.Log("NEGATIVE CONTROL: timer-only reclaim")
		reclaim = timerReclaim
	}
	result := runQuotaRig(t, reclaim, quotaRigOptions{})
	t.Logf("reclaim under test (timer-only: %t): %s", timer, result)
	require.LessOrEqual(t, result.worst, quotaRigEpsilon, "admissions exceeded B + R×elapsed: %s", result.where)
	if !timer {
		// Only the missing peer and the crashed incarnation were fenced, and the reaper closed
		// both. (A timer-only reclaim closes them as TIMER, and must fail on the bound alone.)
		require.EqualValues(t, 2, result.fencedCloses, "%s", result)
	}
}

// requireTimerReclaimCaught checks what a timer-only reclaim admits beyond the bound: the idle
// peer's whole grant, which the bucket refilled while the idle peer could still spend it, less at
// most one tick of refill. Anything less means the rig no longer sees the over-admission.
func requireTimerReclaimCaught(t *testing.T, result quotaRigResult) {
	t.Helper()
	floor := float64(quotaRigIdle) - quotaRigCeiling.RatePerSecond*quotaRigTick.Seconds()
	require.GreaterOrEqual(t, result.worst, floor, "a timer-only reclaim must break the bound by the idle grant, or the rig proves nothing: %s", result.where)
}

// The negative control, kept in CI: closing a reservation because it is old lets its holder
// keep spending tokens the bucket has already refilled, and the rig must see the excess.
func TestIntegrationReplayQuotaTimerReclaimIsCaught(t *testing.T) {
	result := runQuotaRig(t, timerReclaim, quotaRigOptions{})
	t.Logf("NEGATIVE CONTROL, timer-only reclaim (an excess here is the expected result): %s", result)
	requireTimerReclaimCaught(t, result)
}

// A slow store changes nothing the rig measures. The wall-clock rig this replaced let the store's
// speed decide the scenario: with every query 15 ms late, its timer-only control stopped breaking
// the bound (an excess of about -50 where a fast store gave +37), so the guard's own negative
// control could go red, or worse, a real over-admission could hide. On the store clock the
// control breaks the bound by exactly the idle peer's grant however slow the store is.
func TestIntegrationReplayQuotaTimerReclaimIsCaughtOnASlowStore(t *testing.T) {
	result := runQuotaRig(t, timerReclaim, quotaRigOptions{readDelay: 15 * time.Millisecond})
	t.Logf("NEGATIVE CONTROL on a slow store, timer-only reclaim (an excess here is the expected result): %s", result)
	requireTimerReclaimCaught(t, result)
}

// Duplicate grant replies, uncertain closes and a lower ceiling with credits
// outstanding, each on a real store.
func TestIntegrationReplayQuotaEdgeCases(t *testing.T) {
	mgr := newPostgresManager(t, "itquotaedge")
	a, b := NewApi(mgr), NewApi(newPostgresManager(t, "itquotaedge"))
	ctx := core.WithTenant(context.Background(), fmt.Sprintf("quota-edge-%d", time.Now().UnixNano()))
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 0.001, Burst: 100}

	// Duplicate grant replies: the same request on two replicas at once moves tokens once.
	req := ReplayQuotaIssue{RequestID: "dup", Holder: "pod/1", Scope: "http", Tokens: 30}
	grants := make(chan ReplayQuotaReservation, 8)
	var group sync.WaitGroup
	for i := range cap(grants) {
		group.Go(func() {
			api := a
			if i%2 == 1 {
				api = b
			}
			g, err := api.IssueReplayQuota(ctx, ceiling, req)
			assert.NoError(t, err)
			grants <- g
		})
	}
	group.Wait()
	close(grants)
	var id string
	for g := range grants {
		if id == "" {
			id = g.ID
		}
		require.Equal(t, id, g.ID)
	}
	account, err := a.ReplayQuota(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 30, account.Reserved)

	// Uncertain closes: concurrent retries of one close reduce E once.
	for range 4 {
		group.Go(func() { assert.NoError(t, b.CloseReplayQuota(ctx, ceiling, "pod/1", id, 12)) })
	}
	group.Wait()
	account, err = a.ReplayQuota(ctx)
	require.NoError(t, err)
	require.Zero(t, account.Reserved)
	require.InDelta(t, 70, account.Free, 0.01, "18 unspent tokens were burned")

	// A lower ceiling with credits outstanding opens a generation, burns free tokens down to the
	// lower burst less what is outstanding, and applies only after the old grant closes.
	held, err := a.IssueReplayQuota(ctx, ceiling, ReplayQuotaIssue{RequestID: "held", Holder: "pod/2", Scope: "mqtt", Tokens: 40})
	require.NoError(t, err)
	lower := ReplayQuotaCeiling{Version: 2, RatePerSecond: 0.001, Burst: 25}
	_, err = b.IssueReplayQuota(ctx, lower, ReplayQuotaIssue{RequestID: "after", Holder: "pod/3", Scope: "mqtt", Tokens: 1})
	require.ErrorIs(t, err, ErrReplayQuotaExhausted, "outstanding credits exceed the lower burst, so nothing is free")
	var ok bool
	require.NoError(t, b.PersistInTx(ctx, func(tx *gorm.DB) error {
		ok, err = DebitReplayQuota(ctx, tx, lower, 1)
		return err
	}))
	require.False(t, ok)
	account, err = a.ReplayQuota(ctx)
	require.NoError(t, err)
	require.True(t, account.Draining())
	require.Equal(t, held.Generation+1, account.Generation)
	require.Zero(t, account.Free)
	require.EqualValues(t, 40, account.Reserved)

	require.NoError(t, a.CloseReplayQuota(ctx, lower, "pod/2", held.ID, 40))
	account, err = a.ReplayQuota(ctx)
	require.NoError(t, err)
	require.False(t, account.Draining())
	require.Equal(t, 25.0, account.Burst)
	require.LessOrEqual(t, account.Free+float64(account.Reserved), 25.0)

	// Closed reservations leave once their holders are fenced and retention has elapsed.
	// A refused issue still commits the raised ceiling, so the retry refills at the new rate.
	faster := ReplayQuotaCeiling{Version: 3, RatePerSecond: 1000, Burst: 25}
	open, err := a.IssueReplayQuota(ctx, faster, ReplayQuotaIssue{RequestID: "open", Holder: "pod/4", Scope: "mqtt", Tokens: 1})
	if errors.Is(err, ErrReplayQuotaExhausted) {
		time.Sleep(50 * time.Millisecond)
		open, err = a.IssueReplayQuota(ctx, faster, ReplayQuotaIssue{RequestID: "open", Holder: "pod/4", Scope: "mqtt", Tokens: 1})
	}
	require.NoError(t, err)
	require.NoError(t, a.FenceReplayQuotaHolder(ctx, "pod/1"))
	require.NoError(t, a.FenceReplayQuotaHolder(ctx, held.Holder))
	_, err = a.PruneReplayQuotaReservations(ctx, time.Now().Add(ReplayQuotaReservationRetention+time.Hour))
	require.NoError(t, err)
	var left []ReplayQuotaReservation
	require.NoError(t, a.RDB.DB(ctx).Find(&left).Error)
	require.Len(t, left, 1)
	require.Equal(t, open.ID, left[0].ID)
}

// The appended migration is individually re-runnable, including after a partial run.
func TestIntegrationReplayQuotaMigrationIsRerunnable(t *testing.T) {
	mgr := newPostgresManager(t, "itquotamig")
	sys := mgr.Database.WithContext(core.WithSystemContext(context.Background()))
	m := NewReplayQuotaSchema()
	require.NoError(t, m.Migrate(sys), "a second pass over the finished schema")
	require.NoError(t, sys.Exec(`DROP INDEX "event-management".idx_replay_quota_reservations_closed`).Error)
	require.NoError(t, sys.Exec(`ALTER TABLE "event-management".replay_budgets DROP COLUMN dry_run_tokens`).Error)
	require.NoError(t, m.Migrate(sys), "replayed from the top over a half-built schema")
	version := NewReplayQuotaCeilingVersionSchema()
	require.NoError(t, version.Migrate(sys))
	require.NoError(t, version.Migrate(sys), "the ceiling version migration is rerunnable")
	epoch := NewReplayQuotaEpochSchema()
	require.NoError(t, epoch.Migrate(sys))
	require.NoError(t, epoch.Migrate(sys), "the database epoch migration is rerunnable")
	require.Error(t, sys.Exec(`INSERT INTO "event-management".replay_cutoffs (route, generation, last_sequence, tenant_id)
		VALUES ('h', -1, 0, 'acme')`).Error, "a fence belongs to no tenant")
}
