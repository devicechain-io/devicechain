// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This file is the reconciler's claim machinery: which intents are due, and the fenced
// acquire / renew / complete of one evaluation. It decides nothing about WHAT an evaluation finds;
// the evaluation (the seam walk, the outcome matrix, the standing and status) is a caller that
// holds a Claim, and everything it learns reaches the database through CompleteEvaluation.
//
// 🔴 THE CLAIM IS A FENCING TOKEN, NOT A LOCK. Acquisition bumps intent_runtime.claim_gen and the
// returned generation is the evaluation's identity. Every later write carries
// "claim_gen = $gen AND claim_until IS NOT NULL" in its WHERE, so a worker that stalled past its
// lease and was taken over (which bumped the generation) writes nothing, whatever the clocks say,
// and a completion that already ran has consumed the claim (claim_until is NULL), so replaying it
// matches no row and moves no counter.
//
// Every time that decides a claim is the database's clock (clock_timestamp()), never a pod's, so
// replicas with skewed clocks agree on who holds what. SQLite, which the unit tests use, has no such
// clock: Api.Now stands in for it there.

const (
	// ClaimLease is how long an acquisition or renewal holds a claim.
	ClaimLease = 60 * time.Second
	// MaxCandidatesPerPass bounds the hints one pass of one replica considers.
	MaxCandidatesPerPass = 20
	// DiscardStreakUnstable is the number of discarded evaluations in a row after which the
	// intent's health is OBSERVATION_UNSTABLE.
	DiscardStreakUnstable = 5
	// CompleteIdleTimeout ends a completion transaction a stalled pod left open
	// (idle_in_transaction_session_timeout), far inside the erasure settle window.
	CompleteIdleTimeout = 30 * time.Second

	maxPassLen = 32
)

// ErrClaimLost is returned by RenewClaim and CompleteEvaluation when the claim is no longer this
// evaluation's: another worker took it over, or this completion already ran. The caller abandons
// the evaluation and writes nothing.
var ErrClaimLost = errors.New("the evaluation's claim is no longer held; another worker took it over or it already completed")

// AcquireOutcome is how an acquisition ended.
type AcquireOutcome string

const (
	// AcquireClaimed: the caller holds the claim.
	AcquireClaimed AcquireOutcome = "CLAIMED"
	// AcquireHeld: not due, or someone holds a live claim. Nothing was written.
	AcquireHeld AcquireOutcome = "HELD"
	// AcquireParked: the intent's lifecycle is not reconciled, so its due time was cleared and its
	// claim released. It is not offered again until a lifecycle change schedules it.
	AcquireParked AcquireOutcome = "PARKED"
	// AcquireGone: the intent no longer exists (soft-deleted or never did).
	AcquireGone AcquireOutcome = "GONE"
)

// TickCandidate is a hint: this intent may be due. Everything after it runs under the tenant's own
// context and re-checks.
type TickCandidate struct {
	TenantID string
	IntentID int64
}

// Claim is one evaluation's identity and the state it started from.
type Claim struct {
	TenantID string
	IntentID int64
	// Gen is the fencing token: the runtime row's claim_gen at acquisition.
	Gen  int64
	Pass string
	// Epoch, Lifecycle, Version and Mode are what the intent was at acquisition. A completion
	// re-reads the epoch and lifecycle under a share lock and refuses to write over a different one.
	Epoch      int64
	Lifecycle  intent.Lifecycle
	Version    int32
	Mode       string
	AcquiredAt time.Time
	// Runtime is the runtime row as acquisition left it. The claim holder is the only writer of the
	// row's bookkeeping, so it stays true for the evaluation.
	Runtime IntentRuntime
}

// tickHooks are test seams into the claim machinery; zero in production.
type tickHooks struct {
	// acquired runs after a claim is taken, before AcquireIntent returns.
	acquired func(*Claim)
	// beforeFence, afterFence and beforeCommit run inside the completion transaction, around the
	// erasure fence read and just before commit. Returning an error rolls the transaction back.
	beforeFence  func(*Claim) error
	afterFence   func(*Claim) error
	beforeCommit func(*Claim) error
}

// now is the database clock's stand-in where there is none (SQLite).
func (api *Api) now() time.Time {
	if api.Now != nil {
		return api.Now().UTC()
	}
	return time.Now().UTC()
}

// dbNow reads the clock every pod shares: the database's on PostgreSQL.
func (api *Api) dbNow(db *gorm.DB) (time.Time, error) {
	if !isPostgres(db) {
		return api.now(), nil
	}
	var now time.Time
	if err := db.Raw("SELECT clock_timestamp()").Scan(&now).Error; err != nil {
		return time.Time{}, err
	}
	return now.UTC(), nil
}

// tickTx runs fn as one reconciler transaction under the tenant's context: lock waits bounded and
// the database clock read inside it. idle is the idle_in_transaction_session_timeout for the
// transaction (0 leaves the session's).
func (api *Api) tickTx(ctx context.Context, tenant string, idle time.Duration, fn func(tx *gorm.DB, now time.Time) error) error {
	if tenant == "" {
		return errors.New("a reconciler operation needs a tenant")
	}
	ctx = core.WithTenant(ctx, tenant)
	timeout := api.LockTimeout
	if timeout <= 0 {
		timeout = DefaultLockTimeout
	}
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if isPostgres(tx) {
			if err := tx.Exec("SELECT set_config('lock_timeout', ?, true)", fmt.Sprintf("%dms", timeout.Milliseconds())).Error; err != nil {
				return err
			}
			if idle > 0 {
				if err := tx.Exec("SELECT set_config('idle_in_transaction_session_timeout', ?, true)", fmt.Sprintf("%dms", idle.Milliseconds())).Error; err != nil {
					return err
				}
			}
		}
		now, err := api.dbNow(tx)
		if err != nil {
			return err
		}
		return fn(tx, now)
	})
}

// reconciledLifecycles is every lifecycle the reconciler evaluates, derived from intent.Reconciled
// rather than written out, so a lifecycle that becomes reconciled is selected without an edit here.
func reconciledLifecycles() []string {
	var out []string
	for _, l := range []intent.Lifecycle{intent.LifecycleDraft, intent.LifecycleShadow, intent.LifecycleActive,
		intent.LifecycleSuspended, intent.LifecycleRetired} {
		if intent.Reconciled(l) {
			out = append(out, string(l))
		}
	}
	return out
}

// intentTickCandidates is the reconciler's cross-tenant read: (tenant, intent) hints for the
// intents a pass may evaluate. It is sanctioned in core/test/systemcontext_repo_test.go and
// returns nothing a caller may act on without re-checking under that tenant's own context.
//
// An intent is a candidate when its lifecycle is one the reconciler evaluates and its runtime row
// is missing, unscheduled, or due and not under a live claim. They are ranked PER TENANT, so one
// tenant with fifty due intents cannot fill the pass and starve another's first: the pass takes the
// first-ranked of every tenant before the second-ranked of any, then the limit applies.
func (api *Api) intentTickCandidates(ctx context.Context, limit int) ([]TickCandidate, error) {
	if limit < 1 {
		limit = MaxCandidatesPerPass
	}
	lifecycles := reconciledLifecycles()
	if len(lifecycles) == 0 {
		return nil, nil
	}
	db := api.RDB.DB(core.WithSystemContext(ctx))
	now, err := api.dbNow(db)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		TenantID string
		IntentID int64
	}
	err = db.Raw(`SELECT tenant_id, intent_id FROM (
 SELECT i.tenant_id AS tenant_id, i.id AS intent_id, r.next_due_at AS due,
        row_number() OVER (PARTITION BY i.tenant_id ORDER BY r.next_due_at ASC NULLS FIRST, i.id ASC) AS rn
   FROM intents i
   LEFT JOIN intent_runtime r ON r.tenant_id = i.tenant_id AND r.intent_id = i.id
  WHERE i.deleted_at IS NULL AND i.lifecycle IN ?
    AND (r.intent_id IS NULL OR
         ((r.next_due_at IS NULL OR r.next_due_at <= ?) AND (r.claim_until IS NULL OR r.claim_until < ?)))
 ) ranked
 WHERE rn <= ?
 ORDER BY rn ASC, due ASC NULLS FIRST, tenant_id ASC, intent_id ASC
 LIMIT ?`, lifecycles, now, now, limit, limit).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("selecting reconciler candidates: %w", err)
	}
	out := make([]TickCandidate, len(rows))
	for i, r := range rows {
		out[i] = TickCandidate{TenantID: r.TenantID, IntentID: r.IntentID}
	}
	return out, nil
}

// intentPruneCandidates is the prune pass's cross-tenant read: (tenant, intent) hints for the
// intents that hold at least one plan row the retention rule lets go of. It is sanctioned in
// core/test/systemcontext_repo_test.go, selects ids only, and deletes nothing: each deletion after
// it runs under that tenant's own context and decides again what may go (PruneIntentPlans).
//
// A plan row is prunable when it is beyond the newest keep rows of its intent, or older than
// retention by the database's clock, and is neither the intent's newest plan nor the one its
// runtime row names as last_plan_id. The rule is the same one PruneIntentPlans applies, so an intent stops being a
// candidate once it has nothing left to prune, and the candidates are never a standing list of
// intents the pass can do nothing for.
func (api *Api) intentPruneCandidates(ctx context.Context, keep int, retention time.Duration, limit int) ([]TickCandidate, error) {
	if keep < 1 || limit < 1 || retention <= 0 {
		return nil, errors.New("the prune candidate read needs a positive keep count, retention and limit")
	}
	db := api.RDB.DB(core.WithSystemContext(ctx))
	now, err := api.dbNow(db)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		TenantID string
		IntentID int64
	}
	err = db.Raw(`SELECT tenant_id, intent_id FROM (
 SELECT p.tenant_id AS tenant_id, p.intent_id AS intent_id, p.id AS id, p.evaluated_at AS evaluated_at,
        r.last_plan_id AS last_plan_id,
        row_number() OVER (PARTITION BY p.tenant_id, p.intent_id ORDER BY p.id DESC) AS rn
   FROM intent_plans p
   LEFT JOIN intent_runtime r ON r.tenant_id = p.tenant_id AND r.intent_id = p.intent_id
 ) ranked
 WHERE rn > 1 AND (last_plan_id IS NULL OR id <> last_plan_id) AND (rn > ? OR evaluated_at < ?)
 GROUP BY tenant_id, intent_id
 ORDER BY tenant_id ASC, intent_id ASC
 LIMIT ?`, keep, now.Add(-retention), limit).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("selecting prune candidates: %w", err)
	}
	out := make([]TickCandidate, len(rows))
	for i, r := range rows {
		out[i] = TickCandidate{TenantID: r.TenantID, IntentID: r.IntentID}
	}
	return out, nil
}

func timeValue(t time.Time) sql.NullTime { return sql.NullTime{Time: t.UTC(), Valid: true} }

// AcquireIntent tries to claim one intent for evaluation, under the tenant's own context. In one
// transaction it reads the intent's epoch and lifecycle, makes sure the runtime row exists, and
// takes the claim with a conditional update that matches only a due row nobody holds live.
//
// A lifecycle the reconciler does not evaluate PARKS the row (due time and claim cleared) instead,
// so a suspended or retired intent is not offered again.
func (api *Api) AcquireIntent(ctx context.Context, tenant string, intentID int64, pass string) (*Claim, AcquireOutcome, error) {
	if pass == "" || len(pass) > maxPassLen {
		return nil, "", fmt.Errorf("a claim's pass identifier must be 1 to %d bytes", maxPassLen)
	}
	var claim *Claim
	outcome := AcquireHeld
	err := api.tickTx(ctx, tenant, 0, func(tx *gorm.DB, now time.Time) error {
		var found []Intent
		if err := tx.Where("tenant_id = ? AND id = ?", tenant, intentID).Limit(1).Find(&found).Error; err != nil {
			return err
		}
		if len(found) == 0 {
			outcome = AcquireGone
			return nil
		}
		in := found[0]
		mode, modeErr := intent.PlanMode(intent.Lifecycle(in.Lifecycle))
		if modeErr != nil {
			outcome = AcquireParked
			return parkRuntime(tx, tenant, intentID)
		}
		if err := ensureRuntime(tx, tenant, intentID); err != nil {
			return err
		}
		res := tx.Model(&IntentRuntime{}).
			Where("tenant_id = ? AND intent_id = ?", tenant, intentID).
			Where("(next_due_at IS NULL OR next_due_at <= ?) AND (claim_until IS NULL OR claim_until < ?)", now, now).
			Updates(map[string]any{
				"claim_gen":   gorm.Expr("claim_gen + 1"),
				"claimed_by":  pass,
				"claim_until": timeValue(now.Add(ClaimLease)),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		var rt IntentRuntime
		if err := tx.Where("tenant_id = ? AND intent_id = ?", tenant, intentID).Take(&rt).Error; err != nil {
			return err
		}
		claim = &Claim{
			TenantID: tenant, IntentID: intentID, Gen: rt.ClaimGen, Pass: pass,
			Epoch: in.Epoch, Lifecycle: intent.Lifecycle(in.Lifecycle), Version: in.PublishedVersion.Int32,
			Mode: mode, AcquiredAt: now, Runtime: rt,
		}
		outcome = AcquireClaimed
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if claim != nil && api.tick.acquired != nil {
		api.tick.acquired(claim)
	}
	return claim, outcome, nil
}

// ensureRuntime creates the intent's runtime row when it has none. It is a typed create under the
// tenant's context (so the tenant and erasure-fence callbacks run), never part of the
// cross-tenant candidate pass.
func ensureRuntime(tx *gorm.DB, tenant string, intentID int64) error {
	return tx.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&IntentRuntime{IntentId: intentID, TenantId: tenant}).Error
}

// parkRuntime clears a runtime row's due time and claim: the intent is not reconciled.
func parkRuntime(tx *gorm.DB, tenant string, intentID int64) error {
	return tx.Model(&IntentRuntime{}).Where("tenant_id = ? AND intent_id = ?", tenant, intentID).
		Updates(map[string]any{"next_due_at": nil, "claim_until": nil}).Error
}

// RenewClaim extends the claim by another lease. Zero rows matched means a takeover (or an
// already-completed evaluation): ErrClaimLost, and the caller aborts and writes nothing.
func (api *Api) RenewClaim(ctx context.Context, c *Claim) error {
	return api.tickTx(ctx, c.TenantID, 0, func(tx *gorm.DB, now time.Time) error {
		res := tx.Model(&IntentRuntime{}).
			Where("tenant_id = ? AND intent_id = ? AND claim_gen = ? AND claim_until IS NOT NULL", c.TenantID, c.IntentID, c.Gen).
			Updates(map[string]any{"claim_until": timeValue(now.Add(ClaimLease))})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrClaimLost
		}
		return nil
	})
}

// CompletionEvent is one journal entry a completion appends (STATUS, OWNER_STANDING, ...).
type CompletionEvent struct {
	Kind string
	Code string
}

// Completion is everything one finished evaluation hands back. It carries conclusions, never
// reasons from a dependency: a rejection's free text is not stored anywhere.
type Completion struct {
	Outcome intent.Outcome
	// MinIntervalSeconds is the published spec's reconcile interval, and Wall the evaluation's wall
	// time: together with the stored backoff step they give the next due time
	// (intent.NextDelaySeconds).
	MinIntervalSeconds int64
	Wall               time.Duration

	// InputsDigest becomes last_inputs_digest and Plan is the evidence row; both Recorded only.
	InputsDigest string
	Plan         *IntentPlan

	// Status is the would-be status of THIS evaluation, written on every completion, so a BLOCKED
	// that no longer applies clears. Its health is not a field: CompleteEvaluation derives it from
	// the outcome (HealthAfter), so the two cannot disagree.
	Status     string
	StatusCode string

	// OwnerQualifies, when set, replaces the stored standing answer (a NULL value is "no answer").
	// Nil leaves it, which is what a transport failure does.
	OwnerQualifies *sql.NullBool
	// ReplaceMembers, Recorded only, replaces last_member_ids with MemberIDs (nil clears it).
	ReplaceMembers bool
	MemberIDs      []byte
	// Readiness, when set, replaces the stored readiness answer and stamps when it was asked.
	Readiness *sql.NullBool

	Events []CompletionEvent
}

// CompleteResult says what a completion did.
type CompleteResult struct {
	// Parked: the lifecycle is no longer reconciled; only the park was written.
	Parked bool
	// EpochMoved: the intent's epoch moved under the evaluation; nothing it found was written and
	// the claim was released for an immediate re-evaluation.
	EpochMoved bool
	PlanID     uint
	NextDueAt  time.Time
	Health     intent.Health
}

// HealthAfter is the health a completion with outcome records, given the discard streak the
// evaluation started from. An evaluator computes its would-be status with it, so the status and the
// stored health cannot disagree.
func HealthAfter(outcome intent.Outcome, discardStreakBefore int32) intent.Health {
	switch outcome {
	case intent.OutcomeDependencyFailure:
		return intent.HealthDependencyUnavailable
	case intent.OutcomeDiscarded:
		if discardStreakBefore+1 >= DiscardStreakUnstable {
			return intent.HealthObservationUnstable
		}
	}
	return intent.HealthOK
}

func (c Completion) validate() error {
	switch c.Outcome {
	case intent.OutcomeRecorded:
		if c.Plan == nil || c.InputsDigest == "" {
			return errors.New("a recorded completion carries its plan and inputs digest")
		}
	case intent.OutcomeUnchanged, intent.OutcomeDiscarded, intent.OutcomeDependencyFailure:
		if c.Plan != nil || c.InputsDigest != "" || c.ReplaceMembers {
			return fmt.Errorf("a %s completion records no plan, inputs digest or member set", c.Outcome)
		}
	default:
		return fmt.Errorf("unknown completion outcome %q", c.Outcome)
	}
	for _, e := range c.Events {
		if e.Kind == "" || len(e.Kind) > 32 || len(e.Code) > 64 {
			return fmt.Errorf("a completion event needs a kind of at most 32 bytes and a code of at most 64 (%q, %q)", e.Kind, e.Code)
		}
	}
	return nil
}

// CompleteEvaluation is the one transaction that ends an evaluation, whatever its outcome:
//
//  1. the erasure fence is read, so a completion that STARTS after the plant is refused. A
//     completion that read "no fence" and commits after it does commit; its rows carry tenant_id
//     and the purge sweeps them, which is what bounds the window (and why this transaction holds
//     no remote call and ends itself if the pod stalls);
//  2. the intent's epoch and lifecycle are re-read under a share lock, so a lifecycle writer
//     cannot interleave. A lifecycle no longer reconciled PARKS; an epoch that moved releases the
//     claim and writes nothing else;
//  3. the FENCING WRITE, first and conditional: it matches only this generation's live claim, and
//     zero rows roll everything back (ErrClaimLost). It consumes the claim, so a replay matches
//     nothing;
//  4. the plan row (Recorded) and the journal events, carrying claim_gen.
//
// A completion is never retried in code. A failed commit leaves the claim to expire and the next
// holder evaluates again; uix_intent_plans_claim makes a second plan for one evaluation
// impossible whatever happens.
func (api *Api) CompleteEvaluation(ctx context.Context, c *Claim, done Completion) (CompleteResult, error) {
	var res CompleteResult
	if err := done.validate(); err != nil {
		return res, err
	}
	idle := api.CompleteIdleTimeout
	if idle <= 0 {
		idle = CompleteIdleTimeout
	}
	err := api.tickTx(ctx, c.TenantID, idle, func(tx *gorm.DB, now time.Time) error {
		res = CompleteResult{}
		if h := api.tick.beforeFence; h != nil {
			if err := h(c); err != nil {
				return err
			}
		}
		if err := rdb.ReadFenceIfEnforced(ctx, tx, c.TenantID); err != nil {
			return err
		}
		if h := api.tick.afterFence; h != nil {
			if err := h(c); err != nil {
				return err
			}
		}
		var cur []Intent
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id", "epoch", "lifecycle").
			Where("tenant_id = ? AND id = ?", c.TenantID, c.IntentID).Limit(1).Find(&cur).Error; err != nil {
			return err
		}
		// fence applies fields under the claim's own predicate and reports a lost claim.
		fence := func(fields map[string]any) error {
			r := tx.Model(&IntentRuntime{}).
				Where("tenant_id = ? AND intent_id = ? AND claim_gen = ? AND claim_until IS NOT NULL", c.TenantID, c.IntentID, c.Gen).
				Updates(fields)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected == 0 {
				return ErrClaimLost
			}
			return nil
		}
		if len(cur) == 0 || !intent.Reconciled(intent.Lifecycle(cur[0].Lifecycle)) {
			res.Parked = true
			return fence(map[string]any{"next_due_at": nil, "claim_until": nil})
		}
		if cur[0].Epoch != c.Epoch {
			res.EpochMoved, res.NextDueAt = true, now
			return fence(map[string]any{"next_due_at": timeValue(now), "claim_until": nil})
		}

		fields, delay, health, err := done.fields(c, now)
		if err != nil {
			return err
		}
		res.NextDueAt, res.Health = now.Add(delay), health
		if err := fence(fields); err != nil {
			return err
		}
		if done.Plan != nil {
			plan := *done.Plan
			plan.ID, plan.TenantId, plan.IntentId = 0, c.TenantID, c.IntentID
			plan.Version, plan.Epoch, plan.ClaimGen = c.Version, c.Epoch, c.Gen
			plan.Mode, plan.EvaluatedAt, plan.InputsDigest = c.Mode, c.AcquiredAt, done.InputsDigest
			if plan.CompilerBuild == "" {
				plan.CompilerBuild = intent.CompilerBuild
			}
			if err := tx.Create(&plan).Error; err != nil {
				return err
			}
			res.PlanID = plan.ID
			r := tx.Model(&IntentRuntime{}).
				Where("tenant_id = ? AND intent_id = ? AND claim_gen = ?", c.TenantID, c.IntentID, c.Gen).
				Updates(map[string]any{"last_plan_id": sql.NullInt64{Int64: int64(plan.ID), Valid: true}})
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected == 0 {
				return ErrClaimLost
			}
		}
		for _, e := range done.Events {
			ev := IntentEvent{
				TenantId: c.TenantID, IntentId: c.IntentID, At: now, Kind: e.Kind, Code: e.Code,
				Epoch: sql.NullInt64{Int64: c.Epoch, Valid: true}, ClaimGen: sql.NullInt64{Int64: c.Gen, Valid: true},
				Version: sql.NullInt32{Int32: c.Version, Valid: true},
			}
			if err := tx.Create(&ev).Error; err != nil {
				return err
			}
		}
		if h := api.tick.beforeCommit; h != nil {
			return h(c)
		}
		return nil
	})
	if err != nil {
		return CompleteResult{}, err
	}
	return res, nil
}

// fields is the fencing write's SET list, by outcome. The table of what each outcome writes lives
// here and nowhere else:
//
//	Recorded    plan row; last_inputs_digest, observed_at set; discard streak and backoff reset
//	Unchanged   no plan; observed_at set; streak and backoff reset; unchanged counters advance
//	Discarded   no plan; digest and observed_at untouched; streak +1 (health at the limit)
//	Dependency  no plan; digest, observed_at and streak untouched; backoff step +1
//
// Every outcome consumes the claim and moves next_due_at, owner_checked_at and the status, and
// stamps the status with the epoch it was computed in (status_epoch).
func (c Completion) fields(claim *Claim, now time.Time) (map[string]any, time.Duration, intent.Health, error) {
	delay, err := intent.NextDelaySeconds(c.Outcome, c.MinIntervalSeconds, c.Wall, claim.Runtime.BackoffStep)
	if err != nil {
		return nil, 0, "", err
	}
	health := HealthAfter(c.Outcome, claim.Runtime.DiscardStreak)
	f := map[string]any{
		"claim_until":      nil,
		"next_due_at":      timeValue(now.Add(time.Duration(delay) * time.Second)),
		"owner_checked_at": timeValue(now),
		"status":           c.Status,
		"status_code":      c.StatusCode,
		"status_at":        timeValue(now),
		"health":           string(health),
		// The epoch the status above was computed in. This write is reached only when the intent's
		// epoch is still the claim's (CompleteEvaluation checks under a share lock), so it is the
		// intent's epoch at commit. The status reader serves a status of the current epoch only.
		"status_epoch": sql.NullInt64{Int64: claim.Epoch, Valid: true},
	}
	switch c.Outcome {
	case intent.OutcomeRecorded, intent.OutcomeUnchanged:
		f["observed_at"] = timeValue(now)
		f["discard_streak"] = 0
		f["backoff_step"] = 0
		// The stretch applied to the asked interval; 0 means none.
		stretch := int64(0)
		if delay > c.MinIntervalSeconds {
			stretch = min(delay, math.MaxInt32)
		}
		f["effective_interval_seconds"] = stretch
		if c.Outcome == intent.OutcomeRecorded {
			f["last_inputs_digest"] = c.InputsDigest
			if c.ReplaceMembers {
				f["last_member_ids"] = c.MemberIDs
			}
		} else {
			f["unchanged_evaluations"] = gorm.Expr("unchanged_evaluations + 1")
			f["last_unchanged_at"] = timeValue(now)
		}
	case intent.OutcomeDiscarded:
		f["discard_streak"] = gorm.Expr("discard_streak + 1")
	case intent.OutcomeDependencyFailure:
		f["backoff_step"] = gorm.Expr("backoff_step + 1")
	}
	if c.OwnerQualifies != nil {
		f["owner_qualifies"] = *c.OwnerQualifies
	}
	if c.Readiness != nil {
		f["bulk_change_ready"] = *c.Readiness
		f["bulk_change_ready_checked_at"] = timeValue(now)
	}
	return f, time.Duration(delay) * time.Second, health, nil
}
