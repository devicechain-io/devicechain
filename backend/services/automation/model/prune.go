// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

// This file is the prune pass: what bounds intent_plans, the area's one table that grows with
// every evaluation that finds something new.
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

// prunable narrows q to the intent's plan rows the retention rule lets go of: not the newest, not
// the one the runtime row names, and either below the count boundary or older than the cutoff.
// boundary is the id of the intent's keep-th newest plan (0 when it has fewer), so the rows below
// it are the ones beyond the count. The select and the delete both pass through here, so they
// cannot disagree about what is kept.
func prunable(tx, q *gorm.DB, tenant string, intentID, newest, boundary int64, cutoff time.Time) *gorm.DB {
	lastPlan := tx.Model(&IntentRuntime{}).Select("last_plan_id").
		Where("tenant_id = ? AND intent_id = ? AND last_plan_id IS NOT NULL", tenant, intentID)
	return q.Where("tenant_id = ? AND intent_id = ?", tenant, intentID).
		Where("id <> ?", newest).
		Where("id NOT IN (?)", lastPlan).
		Where("(id < ? OR evaluated_at < ?)", boundary, cutoff)
}

// PruneIntentPlans deletes one batch of one intent's prunable plan rows, under the tenant's own
// context, and reports how many it deleted and whether more remain. See the file comment for the
// rule and for the two rows it never deletes.
func (api *Api) PruneIntentPlans(ctx context.Context, tenant string, intentID int64, limits PruneLimits) (deleted int64, more bool, err error) {
	limits = limits.withDefaults()
	err = api.tickTx(ctx, tenant, 0, func(tx *gorm.DB, now time.Time) error {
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
		if err := prunable(tx, tx.Model(&IntentPlan{}), tenant, intentID, newest[0], boundary[0], cutoff).
			Order("id ASC").Limit(limits.Batch+1).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) > limits.Batch {
			ids, more = ids[:limits.Batch], true
		}
		if len(ids) == 0 {
			return nil
		}
		res := prunable(tx, tx.Where("id IN ?", ids), tenant, intentID, newest[0], boundary[0], cutoff).Delete(&IntentPlan{})
		if res.Error != nil {
			return res.Error
		}
		deleted = res.RowsAffected
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return deleted, more, nil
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
	candidates, err := p.API.intentPruneCandidates(ctx, limits.Keep, limits.Retention, MaxPruneCandidatesPerPass)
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
	return core.PassResult(visited, failed, lastErr)
}
