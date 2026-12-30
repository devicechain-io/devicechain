// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The prune pass bounds the plans and evaluation journal written by the reconciler.
//
// The retention rule, per intent: a plan row is deleted when it is beyond the newest
// MaxPlansPerIntent rows, or older than PlanRetention. Two rows are never deleted, whatever their
// age or rank:
//
//   - 🔴 THE PLAN AT intent_runtime.last_plan_id. The intent's status rests on it, and the next
//     evaluation reads it to decide whether anything moved. A quiet intent's last plan is older
//     than any retention window, since nothing has changed for it to record a newer one; deleting
//     it would turn a SATISFIED intent into one with no status and force a walk of its target;
//   - the intent's newest plan (which is the same row unless the runtime row is missing).
//
// 🔴 EVERY DELETE IS BOUNDED. One statement deletes at most PruneBatchSize rows, in its own
// transaction, and one pass spends at most MaxPruneBatchesPerIntent of them on an intent and
// considers at most MaxPruneCandidatesPerPass intents. A backlog is worked off over passes, never
// in one statement that holds its locks for as long as the backlog is deep.
//
// A deletion races nothing it could harm. Every plan an evaluation records has a higher id than
// any row that exists, so a row chosen for deletion can never become an intent's newest plan or
// its last_plan_id afterwards; the delete names the kept rows again anyway, in its own statement.

const (
	// PlanRetention is how long a plan row is kept by age.
	PlanRetention = 90 * 24 * time.Hour
	// JournalRetention is the age after which evaluation events can be compacted.
	JournalRetention = 90 * 24 * time.Hour
	// MaxPlansPerIntent is how many of an intent's newest plan rows are kept by count.
	MaxPlansPerIntent = 5000
	// PruneBatchSize is the most rows one delete statement removes.
	PruneBatchSize = 1000
	// PruneInterval is the gap between a replica's prune passes (core.NewPeriodicTask, default jitter).
	PruneInterval = time.Hour
	// MaxPruneCandidatesPerPass bounds the intents one pass considers.
	MaxPruneCandidatesPerPass = 100
	// MaxPruneBatchesPerIntent bounds the batches one pass spends on one intent, so one intent
	// with a deep backlog cannot keep the pass from the others.
	MaxPruneBatchesPerIntent = 5
)

// PruneLimits is the retention rule. The zero value of a field is the build's constant; only a
// test chooses another.
type PruneLimits struct {
	Retention time.Duration
	Keep      int
	Batch     int
}

func (l PruneLimits) withDefaults() PruneLimits {
	if l.Retention <= 0 {
		l.Retention = PlanRetention
	}
	if l.Keep <= 0 {
		l.Keep = MaxPlansPerIntent
	}
	// 🔴 THE BATCH IS CAPPED, NOT ONLY DEFAULTED: no caller can ask for a larger statement.
	if l.Batch <= 0 || l.Batch > PruneBatchSize {
		l.Batch = PruneBatchSize
	}
	return l
}

// unprotectedPlans excludes the newest plan and the plan referenced by runtime. Both the
// candidate reads and the delete use this predicate.
func unprotectedPlans(tx, q *gorm.DB, tenant string, intentID, newest int64) *gorm.DB {
	lastPlan := tx.Model(&IntentRuntime{}).Select("last_plan_id").
		Where("tenant_id = ? AND intent_id = ? AND last_plan_id IS NOT NULL", tenant, intentID)
	return q.Where("tenant_id = ? AND intent_id = ?", tenant, intentID).
		Where("id <> ?", newest).
		Where("id NOT IN (?)", lastPlan)
}

func schedulePrune(tx *gorm.DB, tenant string, id int64, now time.Time) error {
	return tx.Exec(`INSERT INTO intent_prune_queue (tenant_id, intent_id, due_at) VALUES (?, ?, ?)
		ON CONFLICT (intent_id) DO UPDATE SET due_at = excluded.due_at
		WHERE intent_prune_queue.tenant_id = excluded.tenant_id
		  AND (intent_prune_queue.due_at IS NULL OR excluded.due_at < intent_prune_queue.due_at)`,
		tenant, id, now).Error
}

// PruneIntentPlans deletes one batch of one intent's prunable plan rows, under the tenant's own
// context, and reports how many it deleted and whether more remain. See the file comment for the
// rule and for the two rows it never deletes.
func (api *Api) PruneIntentPlans(ctx context.Context, tenant string, intentID int64, limits PruneLimits) (deleted int64, more bool, err error) {
	limits = limits.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, discoveryBudget)
	defer cancel()
	err = api.tickTx(ctx, tenant, CompleteIdleTimeout, func(tx *gorm.DB, now time.Time) error {
		// Serialize this intent's pruning and new evidence. Both writers lock the intent first.
		var in []Intent
		if err := tx.Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).Select("id").
			Where("tenant_id = ? AND id = ?", tenant, intentID).Find(&in).Error; err != nil {
			return err
		}
		if len(in) == 0 {
			return nil
		}
		next, err := pruneEvaluationJournal(tx, tenant, intentID, now, limits.Batch)
		if err != nil {
			return err
		}
		var planDue time.Time
		deleted, more, planDue, err = prunePlans(tx, tenant, intentID, now, limits)
		if err != nil {
			return err
		}
		if next.IsZero() || !planDue.IsZero() && planDue.Before(next) {
			next = planDue
		}
		if !next.IsZero() && !next.After(now) {
			more = true
		}
		var due sql.NullTime
		if !next.IsZero() {
			due = timeValue(next)
		}
		return tx.Exec(`UPDATE intent_prune_queue SET due_at = ? WHERE tenant_id = ? AND intent_id = ?`, due, tenant, intentID).Error
	})
	if err != nil {
		return 0, false, err
	}
	return deleted, more, nil
}

func prunePlans(tx *gorm.DB, tenant string, intentID int64, now time.Time, limits PruneLimits) (deleted int64, more bool, next time.Time, err error) {
	err = func() error {
		deleted, more = 0, false
		plans := func() *gorm.DB {
			return tx.Model(&IntentPlan{}).Where("tenant_id = ? AND intent_id = ?", tenant, intentID).Order("id DESC")
		}
		var newest, boundary []int64
		if err := plans().Limit(1).Pluck("id", &newest).Error; err != nil {
			return err
		}
		if len(newest) == 0 {
			return nil
		}
		if err := plans().Offset(limits.Keep-1).Limit(1).Pluck("id", &boundary).Error; err != nil {
			return err
		}
		if len(boundary) == 0 {
			// Fewer rows than the count keeps: nothing is beyond it, and only age applies.
			boundary = []int64{0}
		}
		cutoff := now.Add(-limits.Retention)
		var ids []int64
		// Oldest first, and one more than the batch, which says whether more remain.
		available := func() *gorm.DB {
			return unprotectedPlans(tx, tx.Model(&IntentPlan{}), tenant, intentID, newest[0])
		}
		if err := available().Where("id < ?", boundary[0]).Order("id ASC").
			Limit(limits.Batch+1).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) <= limits.Batch {
			q := available().Where("evaluated_at < ?", cutoff)
			if len(ids) != 0 {
				q = q.Where("id NOT IN ?", ids)
			}
			var aged []int64
			if err := q.Order("evaluated_at, id").Limit(limits.Batch+1-len(ids)).Pluck("id", &aged).Error; err != nil {
				return err
			}
			ids = append(ids, aged...)
		}
		if len(ids) > limits.Batch {
			ids, more = ids[:limits.Batch], true
		}
		if len(ids) != 0 {
			res := unprotectedPlans(tx, tx.Where("id IN ?", ids), tenant, intentID, newest[0]).
				Where("id < ? OR evaluated_at < ?", boundary[0], cutoff).Delete(&IntentPlan{})
			if res.Error != nil {
				return res.Error
			}
			deleted = res.RowsAffected
		}
		if more {
			next = now
			return nil
		}
		var oldest []time.Time
		if err := available().Order("evaluated_at, id").Limit(1).Pluck("evaluated_at", &oldest).Error; err != nil {
			return err
		}
		if len(oldest) != 0 {
			next = oldest[0].Add(limits.Retention).Add(time.Microsecond)
		}
		return nil
	}()
	return
}

// Keep one opening status immediately before the first retained instant. Lifecycle events are
// stored separately and supply the opening epoch, including when the intent is suspended.
func pruneEvaluationJournal(tx *gorm.DB, tenant string, id int64, now time.Time, batch int) (time.Time, error) {
	var coverage pruneQueueEntry
	if err := tx.Model(&pruneQueueEntry{}).Select("journal_from").Where("tenant_id = ? AND intent_id = ?", tenant, id).Scan(&coverage).Error; err != nil {
		return time.Time{}, err
	}
	events := func() *gorm.DB {
		return tx.Model(&evaluationEvent{}).Where("tenant_id = ? AND intent_id = ?", tenant, id)
	}
	checkpoint := func(floor time.Time) ([]uint, error) {
		var ids []uint
		err := events().Where("kind = 'STATUS' AND at < ?", floor).
			Order("at DESC, id DESC").Limit(1).Pluck("id", &ids).Error
		return ids, err
	}
	var kept []uint
	if coverage.JournalFrom.Valid {
		var err error
		kept, err = checkpoint(coverage.JournalFrom.Time)
		if err != nil {
			return time.Time{}, err
		}
	}
	prunable := func() *gorm.DB {
		q := events()
		if len(kept) != 0 {
			q = q.Where("id <> ?", kept[0])
		}
		return q
	}
	var rows []evaluationEvent
	if err := prunable().Select("id", "at").Where("at < ?", now.Add(-JournalRetention)).
		Order("at, id").Limit(max(1, batch-1)).Find(&rows).Error; err != nil {
		return time.Time{}, err
	}
	if len(rows) != 0 {
		floor := rows[len(rows)-1].At.Add(time.Microsecond)
		if coverage.JournalFrom.Valid && coverage.JournalFrom.Time.After(floor) {
			floor = coverage.JournalFrom.Time
		}
		newKept, err := checkpoint(floor)
		if err != nil {
			return time.Time{}, err
		}
		ids := append([]uint(nil), kept...)
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		kept = newKept
		q := events().Where("id IN ?", ids)
		if len(kept) != 0 {
			q = q.Where("id <> ?", kept[0])
		}
		if err := q.Delete(&evaluationEvent{}).Error; err != nil {
			return time.Time{}, err
		}
		coverage.JournalFrom = timeValue(floor)
		if err := tx.Exec(`UPDATE intent_prune_queue SET journal_from = ? WHERE tenant_id = ? AND intent_id = ?`,
			coverage.JournalFrom, tenant, id).Error; err != nil {
			return time.Time{}, err
		}
	}
	var oldest []time.Time
	if err := prunable().Order("at, id").Limit(1).Pluck("at", &oldest).Error; err != nil {
		return time.Time{}, err
	}
	if len(oldest) == 0 {
		return time.Time{}, nil
	}
	return oldest[0].Add(JournalRetention).Add(time.Microsecond), nil
}

// Pruner is the prune pass: each Pass asks which intents hold prunable plans and deletes a bounded
// number of batches from each.
type Pruner struct {
	API *Api
	// Limits is the retention rule; zero is the build's.
	Limits PruneLimits
	// Report, when set, receives the number of plan rows each delete removed: for metrics.
	Report func(deleted int64)
}

// Pass is one prune pass. An intent that could not be pruned is counted and the pass goes on to
// the next; core.PassResult turns the tally into the pass's outcome.
//
// It does not wait on the broker boundary, unlike the reconciler's pass: it calls no other
// service and deletes only the area's own rows.
func (p *Pruner) Pass(ctx context.Context) error {
	limits := p.Limits.withDefaults()
	candidates, err := p.API.intentPruneCandidates(ctx, MaxPruneCandidatesPerPass)
	if err != nil {
		return err
	}
	visited, failed := 0, 0
	var lastErr error
	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		visited++
		for range MaxPruneBatchesPerIntent {
			deleted, more, err := p.API.PruneIntentPlans(ctx, cand.TenantID, cand.IntentID, limits)
			if err != nil {
				failed, lastErr = failed+1, err
				break
			}
			if p.Report != nil && deleted > 0 {
				p.Report(deleted)
			}
			if !more {
				break
			}
		}
	}
	if failed > 0 && lastErr == nil {
		lastErr = errors.New("an intent's plans could not be pruned")
	}
	if p.Limits.Keep <= 0 {
		limits.Keep = 8192 // Four decisions a minute for a day, plus margin.
	}
	return errors.Join(core.PassResult(visited, failed, lastErr), p.pruneOutcomes(ctx, limits))
}

// Outcome tokens have no v1 queue entry. Visit each tenant with decisions once
// per pass, spending at most one journal batch per tenant. Future approval
// writers must use the same tenant lock (api.write) and re-read the evidence
// under it before inserting a pin. The fence prevents a stale pass crossing purge.
func (p *Pruner) pruneOutcomes(ctx context.Context, limits PruneLimits) error {
	tenants, err := p.API.RDB.TenantsWith(ctx, &OutcomeDecision{})
	if err != nil {
		return err
	}
	_, err = core.ForEachTenant(ctx, tenants, func(ctx context.Context, tenant string) error {
		ctx, cancel := context.WithTimeout(ctx, discoveryBudget)
		defer cancel()
		return p.API.write(ctx, tenant, func(tx *gorm.DB, now time.Time) error {
			// Count across publications. Equal timestamps have a stable digest tie-break.
			rows := func() *gorm.DB {
				return tx.Model(&OutcomeDecision{}).Where("tenant_id = ?", tenant)
			}
			pins := tx.Model(&OutcomeApproval{}).Select("decision_digest").
				Where("tenant_id = ? AND revoked_at IS NULL", tenant)
			newest := rows().Select("digest").Order("evaluated_at DESC, digest DESC").Limit(limits.Keep)
			candidates := rows().Select("digest").Where("digest NOT IN (?)", pins).
				Where("evaluated_at < ? OR digest NOT IN (?)", now.Add(-JournalRetention), newest).
				Order("evaluated_at, digest").Limit(limits.Batch)
			return tx.Where("tenant_id = ? AND digest IN (?)", tenant, candidates).Delete(&OutcomeDecision{}).Error
		})
	})
	return err
}
