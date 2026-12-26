// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"gorm.io/gorm"
)

// A pod of a release that does not know schedules can run beside this one during an upgrade. So that it
// leaves a rollout with a schedule alone, max_in_flight and current_cohort are stored negative: it
// finds no free slot, and no device in the current cohort to judge. The hooks below are the only
// place that converts, so the fields always read as they were given.

func (r UpdateRollout) scheduled() bool { return r.StartAt.Valid }

// storedCohort is what the current_cohort column holds for cohort n.
func (r UpdateRollout) storedCohort(n int) int {
	if r.scheduled() {
		return -n - 1
	}
	return n
}

func (r *UpdateRollout) BeforeCreate(*gorm.DB) error {
	if r.scheduled() {
		r.MaxInFlight = -r.MaxInFlight
	}
	r.CurrentCohort = r.storedCohort(r.CurrentCohort)
	return nil
}

func (r *UpdateRollout) AfterCreate(tx *gorm.DB) error { return r.AfterFind(tx) }

func (r *UpdateRollout) AfterFind(*gorm.DB) error {
	if r.MaxInFlight < 0 {
		r.MaxInFlight = -r.MaxInFlight
	}
	if r.CurrentCohort < 0 {
		r.CurrentCohort = -r.CurrentCohort - 1
	}
	return nil
}

// WaitingUntil is when a RUNNING rollout next tells a device to update, or nil when it may do so now.
func (r UpdateRollout) WaitingUntil(now time.Time) *time.Time {
	if r.State != RolloutRunning || !r.StartAt.Valid || !r.StartAt.Time.After(now) {
		return nil
	}
	return &r.StartAt.Time
}

// RolloutWaitingUntil is WaitingUntil by this service's clock.
func (api *Api) RolloutWaitingUntil(r UpdateRollout) *time.Time { return r.WaitingUntil(api.now()) }
