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

const (
	quotaRigBusy   = 1500 * time.Millisecond // live holders and replay workers saturate the quota
	quotaRigQuiet  = 1500 * time.Millisecond // nobody spends, so the free tokens refill to their cap
	quotaRigBurst  = 1000 * time.Millisecond // everyone spends at once, and the idle peer wakes
	quotaRigTimer  = 400 * time.Millisecond  // the age at which a timer-only reclaim would act
	quotaRigIdle   = 50                      // the idle peer's grant
	quotaRigChunk  = 10                      // an active holder's grant
	quotaRigReplay = 4                       // replay workers
)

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

// worstExcess checks every interval between two admissions: admissions inside it must not
// exceed B + R × its length (plus slack for recording latency). It returns the largest
// excess found and where.
func (l *admissionLog) worstExcess(c ReplayQuotaCeiling, slack float64) (float64, string) {
	l.mu.Lock()
	times := slices.Clone(l.times)
	l.mu.Unlock()
	slices.SortFunc(times, func(a, b time.Time) int { return a.Compare(b) })
	worst, where := -1e18, ""
	for i := range times {
		for j := i; j < len(times); j++ {
			span := times[j].Sub(times[i]).Seconds()
			excess := float64(j-i+1) - (float64(c.Burst) + c.RatePerSecond*span + slack)
			if excess > worst {
				worst = excess
				where = fmt.Sprintf("%d admissions in %.3fs from %s", j-i+1, span, times[i].Format("15:04:05.000"))
			}
		}
	}
	return worst, where
}

type quotaRig struct {
	ctx      context.Context
	replicas []*Api
	log      admissionLog
	start    time.Time
	requests atomic.Int64
	items    atomic.Int64
	lost     atomic.Int64
	jobID    string
	tenant   string
}

// holder names a process incarnation; fences are instance-wide, so each run uses its own.
func (r *quotaRig) holder(name string) string { return r.tenant + ":" + name }

func (r *quotaRig) phase() string {
	switch elapsed := time.Since(r.start); {
	case elapsed < quotaRigBusy:
		return "busy"
	case elapsed < quotaRigBusy+quotaRigQuiet:
		return "quiet"
	case elapsed < quotaRigBusy+quotaRigQuiet+quotaRigBurst:
		return "burst"
	default:
		return "done"
	}
}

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

// liveHolder is one ingest process. It restarts twice: once gracefully, closing what it holds,
// and once by crashing, abandoning its grant. A crashed incarnation is fenced when the rig
// knows it can no longer publish.
func (r *quotaRig) liveHolder(id int, fences chan<- string) error {
	incarnation := 1
	holder := r.holder(fmt.Sprintf("live-%d/%d", id, incarnation))
	local := NewLocalCreditHolder(r.api(id), holder)
	var credits *LocalCredits
	restarted := false
	for {
		phase := r.phase()
		if phase == "done" {
			if credits != nil {
				return r.release(id, holder, credits)
			}
			return nil
		}
		if phase == "quiet" {
			// An idle process keeps what it holds.
			if !restarted && id%2 == 0 && credits != nil {
				// Graceful rollout restart.
				if err := r.release(id, holder, credits); err != nil {
					return err
				}
				credits, restarted = nil, true
				incarnation++
				holder = r.holder(fmt.Sprintf("live-%d/%d", id, incarnation))
				local.Fence()
				local = NewLocalCreditHolder(r.api(id), holder)
			} else if !restarted && credits != nil {
				// Crash: the grant is abandoned unspent and the identity is fenced later.
				local.Fence()
				select {
				case fences <- holder:
				case <-r.ctx.Done():
					return fmt.Errorf("queue crashed holder fence: %w", r.ctx.Err())
				}
				credits, restarted = nil, true
				incarnation++
				holder = r.holder(fmt.Sprintf("live-%d/%d", id, incarnation))
				local = NewLocalCreditHolder(r.api(id), holder)
			}
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if credits == nil || credits.Remaining() == 0 {
			if credits != nil {
				if err := r.release(id, holder, credits); err != nil {
					return err
				}
				credits = nil
			}
			next, err := r.issue(id, local, quotaRigChunk)
			if errors.Is(err, ErrReplayQuotaExhausted) {
				time.Sleep(3 * time.Millisecond)
				continue
			}
			if err != nil {
				return err
			}
			credits = next
		}
		if credits.Spend(r.ctx, "mqtt", 1) {
			r.log.add(time.Now(), 1)
		}
		if phase == "busy" {
			// Three holders at about 100/s leave room for replay; the burst is greedy.
			time.Sleep(30 * time.Millisecond)
		}
	}
}

// replayWorker debits in the transaction that settles a replay claim. One attempt in five
// loses its settlement to another worker; its debit must roll back with it.
func (r *quotaRig) replayWorker(id int) error {
	for n := 0; ; n++ {
		switch r.phase() {
		case "done":
			return nil
		case "quiet":
			time.Sleep(5 * time.Millisecond)
			continue
		}
		position := int(r.items.Add(1))
		charge := 1 + n%2
		lose := n%5 == 4
		var admittedAt time.Time
		errLost := errors.New("claim settlement lost")
		err := r.api(id).PersistInTx(r.ctx, func(tx *gorm.DB) error {
			ok, err := DebitReplayQuota(r.ctx, tx, quotaRigCeiling, charge)
			if err != nil || !ok {
				return err
			}
			admittedAt, err = readReplayDebitTime(r.ctx, tx)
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
			return nil
		})
		if errors.Is(err, errLost) {
			r.lost.Add(1)
			continue
		}
		if err != nil {
			return err
		}
		if !admittedAt.IsZero() {
			r.log.add(admittedAt, charge)
		} else {
			time.Sleep(3 * time.Millisecond)
		}
	}
}

func runQuotaRig(t *testing.T, reclaim quotaReclaim) (*quotaRig, float64, string) {
	t.Helper()
	instance := "itquotarig"
	replicas := []*Api{NewApi(newPostgresManager(t, instance)), NewApi(newPostgresManager(t, instance))}
	tenant := fmt.Sprintf("quota-%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), tenant), 15*time.Second)
	defer cancel()
	rig := &quotaRig{ctx: ctx, replicas: replicas, jobID: fmt.Sprintf("rig%d", time.Now().UnixNano()%1e12), tenant: tenant}
	setup := time.Now()

	// Enough pending items for every replay attempt the rig can make.
	require.NoError(t, replicas[0].PersistInTx(rig.ctx, func(tx *gorm.DB) error {
		if err := tx.Create(&ReplayJob{ID: rig.jobID, RequestID: "rig", Selectors: "rig", Actor: "rig", CreatedAt: time.Now()}).Error; err != nil {
			return err
		}
		items := make([]ReplayItem, 3000)
		for i := range items {
			items[i] = ReplayItem{JobID: rig.jobID, Position: i + 1, FailureID: "f", Status: ReplayPending, Generation: 1, ClaimUntil: time.Now()}
		}
		return tx.CreateInBatches(items, 1000).Error
	}), "seed pending replay items")
	t.Logf("setup took %s", time.Since(setup))

	// The idle peer takes its grant first, then says nothing until the burst; the missing peer
	// takes one and is never heard from again.
	idleHolder := NewLocalCreditHolder(replicas[0], rig.holder("idle-peer/1"))
	idle, err := rig.issue(0, idleHolder, quotaRigIdle)
	require.NoError(t, err, "issue idle peer's grant")
	require.EqualValues(t, quotaRigIdle, idle.Reservation.Tokens)
	missingHolder := NewLocalCreditHolder(replicas[1], rig.holder("missing-peer/1"))
	_, err = rig.issue(1, missingHolder, quotaRigChunk)
	require.NoError(t, err, "issue missing peer's grant")

	rig.start = time.Now()
	var group sync.WaitGroup
	errs := make(chan error, 32)
	fences := make(chan string, 16)
	run := func(step string, fn func() error) {
		group.Go(func() {
			if err := fn(); err != nil {
				errs <- fmt.Errorf("%s: %w", step, err)
			}
		})
	}
	for i := range 3 {
		run(fmt.Sprintf("live holder %d", i), func() error { return rig.liveHolder(i, fences) })
	}
	for i := range quotaRigReplay {
		run(fmt.Sprintf("replay worker %d", i), func() error { return rig.replayWorker(i) })
	}
	run("refill quota during quiet phase", func() error {
		// During the idle phase let the ledger advance in small steps so the final
		// burst also exercises the available capacity after a quiet interval.
		for phase := rig.phase(); phase != "done"; phase = rig.phase() {
			if phase == "quiet" {
				err := replicas[0].PersistInTx(rig.ctx, func(tx *gorm.DB) error {
					_, err := DebitLiveQuota(rig.ctx, tx, quotaRigCeiling, 0)
					return err
				})
				if err != nil {
					return err
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		return nil
	})
	run("spend idle peer's grant", func() error {
		// Delayed traffic: the idle peer wakes in the burst and spends everything it holds.
		if err := waitQuotaRigBurst(ctx, rig.phase); err != nil {
			return err
		}
		for idle.Spend(rig.ctx, "mqtt", 1) {
			rig.log.add(time.Now(), 1)
		}
		return rig.release(0, rig.holder("idle-peer/1"), idle)
	})
	run("reap fenced reservations", func() error {
		// The reaper: every reservation older than the timer is a candidate. The platform
		// fences the missing peer and crashed incarnations once it knows they are gone.
		fenced := map[string]bool{}
		for rig.phase() != "done" {
			if time.Since(rig.start) > quotaRigBusy/2 && !fenced[rig.holder("missing-peer/1")] {
				fenced[rig.holder("missing-peer/1")] = true
				missingHolder.Fence()
				if err := replicas[1].FenceReplayQuotaHolder(rig.ctx, rig.holder("missing-peer/1")); err != nil {
					return err
				}
			}
			for drained := true; drained; {
				select {
				case holder := <-fences:
					if err := replicas[0].FenceReplayQuotaHolder(rig.ctx, holder); err != nil {
						return err
					}
				default:
					drained = false
				}
			}
			var open []ReplayQuotaReservation
			if err := replicas[0].RDB.DB(rig.ctx).Where("state = ? AND created_at < clock_timestamp() - ?::interval",
				ReplayQuotaOpen, fmt.Sprintf("%d milliseconds", quotaRigTimer.Milliseconds())).Find(&open).Error; err != nil {
				return err
			}
			for _, r := range open {
				if err := reclaim(rig.ctx, replicas[1], r); err != nil && !errors.Is(err, ErrReplayQuotaNotFenced) {
					return err
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		return nil
	})
	workersDone := make(chan struct{})
	go func() {
		group.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-ctx.Done():
		t.Fatalf("wait for quota rig workers: %v", ctx.Err())
	}
	t.Logf("run took %s", time.Since(rig.start))
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	// The ledger agrees with itself: E is exactly what open reservations hold, and F + E ≤ B.
	account, err := replicas[0].ReplayQuota(rig.ctx)
	require.NoError(t, err)
	var open int64
	require.NoError(t, replicas[0].RDB.DB(rig.ctx).Model(&ReplayQuotaReservation{}).Where("state = ?", ReplayQuotaOpen).
		Select("COALESCE(sum(tokens), 0)").Scan(&open).Error)
	require.Equal(t, open, account.Reserved)
	require.LessOrEqual(t, account.Free+float64(account.Reserved), float64(quotaRigCeiling.Burst)+1e-9)

	// The load rig includes both committed debits and simulated lost settlements.
	var settled int64
	require.NoError(t, replicas[0].RDB.DB(rig.ctx).Model(&ReplayItem{}).Where("job_id = ? AND status = ?", rig.jobID, ReplayReplayed).
		Count(&settled).Error)
	require.Positive(t, rig.lost.Load())
	require.Positive(t, settled)

	slack := quotaRigCeiling.RatePerSecond*0.02 + quotaRigReplay*2 + 1
	worst, where := rig.log.worstExcess(quotaRigCeiling, slack)
	t.Logf("%d admissions (%d replay settlements, %d lost); worst interval: %s, excess %.1f over B + R×elapsed + %.0f",
		len(rig.log.times), settled, rig.lost.Load(), where, worst, slack)
	// The rig did real work: it ran near the bound, not far under it.
	require.Greater(t, len(rig.log.times), int(quotaRigCeiling.RatePerSecond*(quotaRigBusy+quotaRigBurst).Seconds()/2))
	return rig, worst, where
}

// Concurrent live grants and replay workers across two replicas, with rollout restarts, a
// crash, an idle peer, a missing peer and delayed traffic, never admit more than
// B + R × elapsed over any interval.
//
// DC_IT_REPLAY_QUOTA_TIMER_RECLAIM=1 swaps in the timer-only reclaim, and this test must then
// fail: that is the negative control, run by hand. TestIntegrationReplayQuotaTimerReclaimIsCaught
// keeps it running in CI.
func TestIntegrationReplayQuotaBoundsLiveAndReplayAdmissions(t *testing.T) {
	reclaim := quotaReclaim(fencedReclaim)
	if os.Getenv("DC_IT_REPLAY_QUOTA_TIMER_RECLAIM") == "1" {
		t.Log("NEGATIVE CONTROL: timer-only reclaim")
		reclaim = timerReclaim
	}
	_, worst, where := runQuotaRig(t, reclaim)
	require.LessOrEqual(t, worst, 0.0, "admissions exceeded B + R×elapsed: %s", where)
}

// The negative control, kept in CI: closing a reservation because it is old lets its holder
// keep spending tokens the bucket has already refilled, and the rig must see the excess.
func TestIntegrationReplayQuotaTimerReclaimIsCaught(t *testing.T) {
	_, worst, where := runQuotaRig(t, timerReclaim)
	require.Greater(t, worst, 0.0, "a timer-only reclaim must break the bound, or the rig proves nothing: %s", where)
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
