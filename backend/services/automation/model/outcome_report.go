// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const trialMinutes = int(promotionDwell / time.Minute)

type OutcomeTrialReport struct {
	Counts, Fresh bool
	// Refusal is the stored reason a refused trial ended for. The window forgets the refusing decision after a day.
	ResetReason, Refusal              string
	CoveredMinutes, LongestGapMinutes int
	Actions, Reasons                  map[string]int
	First, Last                       OutcomeDecision
	DecisionsDigest                   string
	Standing                          StandingAnswer
}

func (r *OutcomeTrialReport) summary() o.Trial {
	return o.Trial{First: o.Endpoint{At: r.First.EvaluatedAt, Digest: r.First.Digest},
		Last: o.Endpoint{At: r.Last.EvaluatedAt, Digest: r.Last.Digest}, CoveredMinutes: r.CoveredMinutes,
		LongestGapMinutes: r.LongestGapMinutes, Actions: r.Actions, Reasons: r.Reasons, DecisionsDigest: r.DecisionsDigest}
}

func readTrialState(ctx context.Context, tx *gorm.DB, tenant string) (*trialState, error) {
	ctx, inc := rdb.ObserveFreshTenantIncarnation(ctx)
	if err := rdb.CheckTenantFence(ctx, tx, tenant); err != nil {
		return nil, err
	}
	_, s, err := loadTrial(tx, tenant, inc)
	return s, err
}

// OutcomeTrialReport ends the 1,440 UTC minute buckets at the latest decision,
// like promotion evidence. Recheck freshness at read time without putting the
// moving database clock in the report. Standing is for the reviewer to judge.
func (api *Api) OutcomeTrialReport(ctx context.Context, token string, version int32) (*OutcomeTrialReport, error) {
	return api.trialReport(ctx, token, version, nil)
}

// A list passes its fenced state and snapshot context to every active report.
func (api *Api) trialReport(ctx context.Context, token string, version int32, s *trialState) (*OutcomeTrialReport, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if core.IsSystemContext(ctx) {
		return nil, ErrSeamUnserved
	}
	r := &OutcomeTrialReport{Actions: map[string]int{}, Reasons: map[string]int{}}
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{StatementTimeout: 2500 * time.Millisecond}, func(ctx context.Context, tx *gorm.DB) error {
		if s == nil {
			s, err = readTrialState(ctx, tx, tenant)
			if err != nil {
				return err
			}
		}
		i := s.index(token, version)
		p, ok := s.Published[token]
		if i < 0 || !ok {
			return refuse(CodeVersionMismatch, "expected the current outcome publication")
		}
		spec, err := trialSpec(s.Targets[i])
		if err != nil {
			return err
		}
		// Stream newest first. One tick per minute plus one overflow witness.
		rows, err := tx.Model(&OutcomeDecision{}).Where("tenant_id = ? AND token = ? AND version = ?", tenant, token, version).
			Order("evaluated_at DESC, digest DESC").Limit(trialMinutes + 1).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		var last trialEvidence
		digests := make([]string, 0, trialMinutes)
		previous, covered := -1, -1
		for rows.Next() {
			var row OutcomeDecision
			if err := tx.ScanRows(rows, &row); err != nil {
				return err
			}
			row.EvaluatedAt = row.EvaluatedAt.UTC()
			offset := 0
			if len(digests) != 0 {
				offset = int(r.Last.EvaluatedAt.Truncate(time.Minute).Sub(row.EvaluatedAt.Truncate(time.Minute)) / time.Minute)
			}
			if offset >= trialMinutes {
				break
			}
			if offset <= previous {
				return refuse(CodeStaleEvidence, "duplicate outcome decision minute")
			}
			previous = offset
			unsigned := row
			unsigned.Digest = ""
			if digest, err := ledger.Digest(unsigned); err != nil || digest != row.Digest {
				return refuse(CodeStaleEvidence, "outcome decision digest mismatch")
			}
			var e trialEvidence
			if err := json.Unmarshal([]byte(row.Evidence), &e); err != nil {
				return err
			}
			b := e.Publication
			if b.Head != p.Head || b.Baseline != p.Baseline || b.Since != p.Since {
				break
			}
			if len(digests) == 0 {
				r.Last, last, r.Standing = row, e, e.Standing
			}
			r.First = row
			digests = append(digests, row.Digest)
			r.Actions[row.Action]++
			if row.Reason != "" {
				r.Reasons[row.Reason]++
			}
			if e.Complete {
				r.CoveredMinutes++
				r.LongestGapMinutes = max(r.LongestGapMinutes, offset-covered-1)
				covered = offset
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		r.LongestGapMinutes = max(r.LongestGapMinutes, trialMinutes-covered-1)
		slices.Reverse(digests)
		r.DecisionsDigest, err = ledger.Digest(digests)
		if err != nil {
			return err
		}
		now, err := api.dbNow(tx)
		if err != nil {
			return err
		}
		r.Fresh = last.fresh(r.Last.EvaluatedAt, spec, now)
		if s.Reset {
			r.ResetReason = string(o.ResetRequired)
		} else if r.First.EvaluatedAt.Equal(p.Since) && r.First.Reason == string(o.BaselineChanged) {
			r.ResetReason = r.First.Reason
		}
		r.Refusal = p.Refusal
		r.Counts = !s.Reset && p.Refusal == "" && !p.Since.IsZero() && !r.Last.EvaluatedAt.Before(p.Since.Add(promotionDwell)) &&
			r.CoveredMinutes*100 >= trialMinutes*90 && r.LongestGapMinutes <= 30 && r.Fresh
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (e trialEvidence) fresh(at time.Time, spec o.Spec, now time.Time) bool {
	return e.Complete && !at.After(now) && e.Result.Window.Evidence(e.Result.AppliedAt()).FreshReadings(spec, now)
}
