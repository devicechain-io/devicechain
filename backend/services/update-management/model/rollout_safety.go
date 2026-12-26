// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger/waves"
	"github.com/devicechain-io/dc-microservice/ota"
	"gorm.io/gorm"
)

// RolloutCohort selects an explicit canary set or a cumulative fleet percentage.
// ManualPromotion gates departure once all members succeed or are skipped/cancelled.
type RolloutCohort struct {
	Name            string
	DeviceTokens    []string
	Percentage      int32
	ManualPromotion bool
	// GroupToken selects the devices of a group. It is replaced by DeviceTokens at creation.
	GroupToken *string `json:"-"`
}

// resolveCanaries replaces each cohort's group by the devices of its published version, so the
// canaries that go first are the ones the group had when the rollout was created. A device outside
// the rollout's own group would only be refused at the start, when the draft can no longer be
// changed, so it is refused here.
func (api *Api) resolveCanaries(ctx context.Context, req *RolloutCreateRequest) error {
	var fleet map[string]bool
	cohorts := slices.Clone(req.Cohorts)
	members := func(group string) ([]string, error) {
		if err := core.ValidateToken(group); err != nil {
			return nil, refuse(CodeInvalidRollout, "groupToken: %v", err)
		}
		if api.Groups == nil {
			return nil, refuse(CodeRolloutGroupUnavailable, "groups cannot be resolved: device-management is not configured")
		}
		devices, _, err := api.resolveRolloutGroup(ctx, group, nil)
		if err == nil && len(devices) == 0 {
			return nil, refuse(CodeInvalidRollout, "group %q has no devices", group)
		}
		return devices, err
	}
	for i := range cohorts {
		c := &cohorts[i]
		if c.GroupToken == nil {
			continue
		}
		if len(cohorts) > waves.MaxCohorts || len(c.DeviceTokens) != 0 || c.Percentage != 0 {
			return refuse(CodeInvalidRollout, "cohort %q: give a group, devices or a percentage, in at most %d cohorts", c.Name, waves.MaxCohorts)
		}
		if fleet == nil {
			all, err := members(req.GroupToken)
			if err != nil {
				return err
			}
			fleet = make(map[string]bool, len(all))
			for _, d := range all {
				fleet[d] = true
			}
		}
		devices, err := members(*c.GroupToken)
		if err != nil {
			return err
		}
		for _, d := range devices {
			if !fleet[d] {
				return refuse(CodeInvalidRollout, "device %q of group %q is not in the rollout's group %q", d, *c.GroupToken, req.GroupToken)
			}
		}
		c.DeviceTokens, c.GroupToken = devices, nil
	}
	req.Cohorts = cohorts
	return nil
}

// RolloutFailureRate counts UPDATED, FAILED, TIMED_OUT and UNKNOWN attempts whose
// server update time lies in the trailing window. Only UPDATED is a success.
type RolloutFailureRate struct {
	Percentage     int32
	WindowSeconds  int32
	MinimumSamples int32
}

func validateSafety(req RolloutCreateRequest) error {
	if err := waves.Validate(wavePlan(req.Cohorts)); err != nil {
		return refuse(CodeInvalidRollout, "%v", err)
	}
	if f := req.FailureRate; f != nil && (f.Percentage < 1 || f.Percentage > 99 || f.WindowSeconds < 1 || f.WindowSeconds > 86400 || f.MinimumSamples < 1 || f.MinimumSamples > MaxRolloutTargets) {
		return refuse(CodeInvalidRollout, "failure rate requires percentage 1..99, windowSeconds 1..86400 and minimumSamples 1..10000")
	}
	return nil
}

func wavePlan(cohorts []RolloutCohort) []waves.Cohort {
	plan := make([]waves.Cohort, len(cohorts))
	for i, c := range cohorts {
		plan[i] = waves.Cohort{Name: c.Name, DeviceTokens: c.DeviceTokens, Percentage: c.Percentage}
	}
	return plan
}

func safetyJSON(v any) sql.NullString {
	b, _ := json.Marshal(v) // these structs contain only JSON primitives
	return sql.NullString{String: string(b), Valid: true}
}

// Cohorts decodes the immutable plan, failing loudly on corrupt stored data.
func (r UpdateRollout) Cohorts() ([]RolloutCohort, error) {
	var out []RolloutCohort
	if r.CohortPlan.Valid {
		if err := json.Unmarshal([]byte(r.CohortPlan.String), &out); err != nil {
			return nil, fmt.Errorf("unreadable cohort plan: %w", err)
		}
	}
	return out, nil
}

// FailureRate decodes the optional safety policy.
func (r UpdateRollout) FailureRate() (*RolloutFailureRate, error) {
	if !r.FailureRatePlan.Valid {
		return nil, nil
	}
	var out RolloutFailureRate
	if err := json.Unmarshal([]byte(r.FailureRatePlan.String), &out); err != nil {
		return nil, fmt.Errorf("unreadable failure rate policy: %w", err)
	}
	return &out, nil
}

// freezeCohorts assigns every frozen device exactly once. Percentages are
// cumulative, rounded up, with a stable order inherited from the frozen group.
func freezeCohorts(r UpdateRollout, devices []string) (map[string]int, error) {
	plan, err := r.Cohorts()
	if err != nil {
		return nil, err
	}
	out, err := waves.Assign(wavePlan(plan), devices)
	if err != nil {
		return nil, refuse(CodeInvalidRollout, "%v", err)
	}
	return out, nil
}

func cohortProgress(tx *gorm.DB, r *UpdateRollout) (RolloutProgress, error) {
	var progress RolloutProgress
	var rows []struct {
		Status       string
		AttemptState sql.NullString
	}
	err := tx.Model(&UpdateRolloutTarget{}).
		Select("update_rollout_targets.status, update_attempts.state AS attempt_state").
		Joins("LEFT JOIN update_attempts ON update_attempts.assignment_id = update_rollout_targets.assignment_id AND update_attempts.tenant_id = update_rollout_targets.tenant_id").
		Where("update_rollout_targets.rollout_id = ? AND update_rollout_targets.cohort = ?", r.ID, r.CurrentCohort).
		Scan(&rows).Error
	if err != nil {
		return progress, err
	}
	for _, row := range rows {
		progress.add(outcomeOf(row.Status, row.AttemptState), 1)
	}
	return progress, nil
}

// PromoteRollout advances the expected settled cohort. Failed or UNKNOWN outcomes
// require overrideFailure. UNKNOWN still occupies a slot after promotion. Repeating an old
// promotion cannot accidentally promote a second cohort, even on another replica.
func (api *Api) PromoteRollout(ctx context.Context, token string, expected int, overrideFailure bool) (*UpdateRolloutView, error) {
	var advanced uint
	_, err := api.transition(ctx, token, func(tx *gorm.DB, r *UpdateRollout) (map[string]any, error) {
		plan, err := r.Cohorts()
		if err != nil {
			return nil, err
		}
		if expected < 0 || expected >= len(plan)-1 {
			return nil, refuse(CodeRolloutStateConflict, "no next cohort")
		}
		if r.CurrentCohort > expected {
			return nil, nil
		}
		if r.CurrentCohort != expected || (r.State != RolloutRunning && !(r.State == RolloutPaused && (r.PauseReason == PauseCohortReady || r.PauseReason == PauseCohortFailed))) {
			return nil, refuse(CodeRolloutStateConflict, "cohort cannot be promoted in this state")
		}
		p, err := cohortProgress(tx, r)
		if err != nil {
			return nil, err
		}
		if p.Total == 0 || p.Pending > 0 || p.InFlight > 0 {
			return nil, refuse(CodeRolloutStateConflict, "cohort targets are still pending or in flight")
		}
		if p.Failures() > 0 && !overrideFailure {
			return nil, refuse(CodeRolloutStateConflict, "failed or unknown cohort outcomes require overrideFailure")
		}
		advanced = r.ID
		return map[string]any{"current_cohort": r.storedCohort(expected + 1), "state": RolloutRunning, "pause_reason": ""}, nil
	})
	if err != nil {
		return nil, err
	}
	if advanced != 0 {
		api.stepInline(ctx, advanced)
	}
	return api.RolloutByToken(ctx, token)
}

// ResumeHaltedRollout explicitly overrides one numbered rate halt. The full
// trailing-window accounting is preserved; a new bad outcome may halt it again.
func (api *Api) ResumeHaltedRollout(ctx context.Context, token string, sequence int, failureThreshold *int) (*UpdateRolloutView, error) {
	return api.resumeRollout(ctx, token, failureThreshold, &sequence)
}

// rateHalt is evaluated under the rollout row lock before spending any slots.
func (api *Api) rateHalt(tx *gorm.DB, r *UpdateRollout) (bool, error) {
	f, err := r.FailureRate()
	if err != nil || f == nil {
		return false, err
	}
	now := api.now()
	var rows []struct {
		ID    uint
		State string
	}
	err = tx.Model(&UpdateRolloutTarget{}).Select("update_attempts.id, update_attempts.state").
		Joins("JOIN update_attempts ON update_attempts.assignment_id = update_rollout_targets.assignment_id AND update_attempts.tenant_id = update_rollout_targets.tenant_id").
		Where("update_rollout_targets.rollout_id = ? AND update_rollout_targets.status = ? AND update_attempts.updated_at >= ? AND update_attempts.updated_at <= ?",
			r.ID, TargetDispatched, now.Add(-time.Duration(f.WindowSeconds)*time.Second), now).Scan(&rows).Error
	if err != nil {
		return false, err
	}
	var acknowledged map[string]bool
	if r.RateOverrideAt.Valid && r.HaltFailureEvidence.Valid {
		if err := json.Unmarshal([]byte(r.HaltFailureEvidence.String), &acknowledged); err != nil {
			return false, fmt.Errorf("unreadable halt evidence: %w", err)
		}
	}
	evidence := map[string]bool{}
	samples, failures, newFailure := 0, 0, false
	for _, row := range rows {
		switch ota.State(row.State) {
		case ota.StateUpdated:
			samples++
		case ota.StateFailed, ota.StateTimedOut, ota.StateUnknown:
			samples++
			failures++
			key := fmt.Sprintf("%d:%s", row.ID, row.State)
			evidence[key] = true
			if !acknowledged[key] {
				newFailure = true
			}
		}
	}
	if samples < int(f.MinimumSamples) || failures*100 <= samples*int(f.Percentage) || !newFailure {
		return false, nil
	}
	err = tx.Model(&UpdateRollout{ID: r.ID, Token: r.Token}).Where("id = ?", r.ID).
		Updates(map[string]any{"halt_sequence": r.HaltSequence + 1, "halt_failures": failures, "halt_samples": samples,
			"halt_failure_evidence": safetyJSON(evidence)}).Error
	return err == nil, err
}
