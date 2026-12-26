// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import "time"

// InFlightLimit is how many devices may be updating at once. A rollout with a schedule stores it
// negated: a pod of a release that does not know schedules, still running during an upgrade, then
// finds no free slot and tells no device.
func (r UpdateRollout) InFlightLimit() int { return max(r.MaxInFlight, -r.MaxInFlight) }

// WaitingUntil is when a RUNNING rollout next tells a device to update, or nil when it may do so now.
func (r UpdateRollout) WaitingUntil(now time.Time) *time.Time {
	if r.State != RolloutRunning || !r.StartAt.Valid || !r.StartAt.Time.After(now) {
		return nil
	}
	return &r.StartAt.Time
}

// RolloutWaitingUntil is WaitingUntil by this service's clock.
func (api *Api) RolloutWaitingUntil(r UpdateRollout) *time.Time { return r.WaitingUntil(api.now()) }
