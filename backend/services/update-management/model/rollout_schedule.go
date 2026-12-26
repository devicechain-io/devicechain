// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import "time"

// WaitingUntil is when a RUNNING rollout next tells a device to update, or nil when it may do so now.
func (r UpdateRollout) WaitingUntil(now time.Time) *time.Time {
	if r.State != RolloutRunning || !r.StartAt.Valid || !r.StartAt.Time.After(now) {
		return nil
	}
	return &r.StartAt.Time
}

// RolloutWaitingUntil is WaitingUntil by this service's clock.
func (api *Api) RolloutWaitingUntil(r UpdateRollout) *time.Time { return r.WaitingUntil(api.now()) }
