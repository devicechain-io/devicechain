// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"fmt"
	"time"
)

const (
	HarborpulseHoldBatch              = "hp-claim-prequeued"
	HarborpulseHoldBulk               = "hp-claim-bulk"
	HarborpulseHoldPullLamp           = "hp-light-pull-1"
	HarborpulseHoldBulkDim            = "55"
	HarborpulseDefectHoldStageMissing = "claim-stage-missing"
)

const (
	enqueueHoldBatch = `mutation($r:CommandBatchCreateRequest!){createCommandBatch(request:$r){batch{accepted}}}`
	placeRigHold     = `mutation($r:ControlHoldPlaceRequest!){placeControlHold(request:$r){token}}`
	createHeldBulk   = `mutation($r:BulkChangeCreateRequest!){createBulkChange(request:$r){dispatch contractDigest}}`
	startHeldBulk    = `mutation($t:String!,$d:String!){startBulkChange(token:$t,contractDigest:$d){dispatch}}`
	readHoldBatch    = `query($c:CommandSearchCriteria!){commands(criteria:$c){results{status}}}`
	readHeldBulk     = `query($t:String!){bulkChange(token:$t){dispatch contractDigest progress{posted}}}`
)

// ScenarioHoldRun identifies the real holds placed by the rig's tenant admin.
type ScenarioHoldRun struct {
	Claims map[string]string
}

func setupHarborpulseHolds(ctx context.Context, rt *Runtime, night *ScenarioShadowNight) error {
	var batch struct {
		CreateCommandBatch struct {
			Batch struct{ Accepted int }
		}
	}
	req := map[string]any{
		"token":        HarborpulseHoldBatch,
		"name":         HarborpulseSetDimKey,
		"payload":      `{"level_pct":35}`,
		"deviceTokens": []string{HarborpulseHoldPullLamp},
		"allowPartial": false,
		"expiresAt":    time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.CommandMgmtGraphQL, enqueueHoldBatch, map[string]any{"r": req}, &batch); err != nil {
		return fmt.Errorf("queue the pre-hold command: %w", err)
	}
	if batch.CreateCommandBatch.Batch.Accepted != 1 {
		return fmt.Errorf("pre-hold batch accepted %d commands, want 1", batch.CreateCommandBatch.Batch.Accepted)
	}

	hold := &ScenarioHoldRun{Claims: map[string]string{}}
	for _, device := range []string{HarborpulseIntentLamp, HarborpulseAirLockPump, HarborpulseHoldPullLamp} {
		var out struct {
			PlaceControlHold struct{ Token string }
		}
		req := map[string]any{
			"scope":     map[string]any{"kind": "DEVICE", "token": device},
			"points":    []any{map[string]any{"kind": "ALL"}},
			"reason":    "Harborpulse East Quay SHADOW rehearsal",
			"expiresAt": time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, placeRigHold, map[string]any{"r": req}, &out); err != nil {
			return fmt.Errorf("place hold on %s: %w", device, err)
		}
		if out.PlaceControlHold.Token == "" {
			return fmt.Errorf("hold on %s returned no claim token", device)
		}
		hold.Claims[device] = out.PlaceControlHold.Token
	}
	if err := postHarborpulseHoldBulk(ctx, rt); err != nil {
		return err
	}
	// Reset the seeded head before the intent watches it. The bulk post and reset
	// each advance the head once. The rig independently reads the posted line.
	head, err := setShadowDim(ctx, rt, HarborpulseIntentLamp, HarborpulseIntentPin, night.Heads[HarborpulseIntentLamp].Revision+2)
	if err != nil {
		return err
	}
	night.Heads[HarborpulseIntentLamp] = head
	night.Hold = hold
	return awaitHoldBatchHeld(ctx, rt, 2*time.Minute, time.Second)
}

// awaitHoldBatchHeld keeps the lamp from polling until the delivery sweep has moved its pre-hold
// command from QUEUED to HELD, where a pull device's command stays until it is pulled. A batch gets
// no dispatch nudge, so that move comes up to one sweep interval (30s) after the enqueue. A verdict
// belongs to the status it was read for: a pull between the move and the verdict worker's next tick
// (1s) is recorded VERDICT_EXPIRED although the hold stands. The first poll is one emit interval (5s)
// after this returns, which leaves the worker several ticks.
func awaitHoldBatchHeld(ctx context.Context, rt *Runtime, limit, poll time.Duration) error {
	deadline, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	criteria := map[string]any{"pageNumber": 1, "pageSize": 2, "batchToken": HarborpulseHoldBatch}
	for status := "unread"; ; {
		var got struct {
			Commands struct{ Results []struct{ Status string } }
		}
		if err := rt.Session.Query(deadline, rt.Endpoints.CommandMgmtGraphQL, readHoldBatch, map[string]any{"c": criteria}, &got); err != nil && deadline.Err() == nil {
			return fmt.Errorf("read the pre-hold command: %w", err)
		}
		if n := len(got.Commands.Results); deadline.Err() != nil {
			return fmt.Errorf("the pre-hold command is still %s after %s, want HELD: %w", status, limit, deadline.Err())
		} else if n != 1 {
			return fmt.Errorf("the pre-hold batch has %d commands, want 1", n)
		}
		switch status = got.Commands.Results[0].Status; status {
		case "HELD":
			return nil
		case "QUEUED":
		default:
			return fmt.Errorf("the pre-hold command is %s before its lamp polled, want HELD", status)
		}
		select {
		case <-deadline.Done(): // reported after the next read
		case <-time.After(poll):
		}
	}
}

func postHarborpulseHoldBulk(ctx context.Context, rt *Runtime) error {
	endpoint := rt.Endpoints.DeviceMgmtGraphQL
	type operation struct {
		Dispatch, ContractDigest string
		Progress                 struct{ Posted int }
	}
	var created struct{ CreateBulkChange operation }
	req := map[string]any{
		"token":        HarborpulseHoldBulk,
		"name":         "East Quay held bulk change",
		"kind":         "config.set",
		"configSet":    map[string]string{"key": HarborpulseIntentDim, "value": HarborpulseHoldBulkDim, "valueType": "LONG"},
		"deviceTokens": []string{HarborpulseIntentLamp},
	}
	if err := rt.Session.Query(ctx, endpoint, createHeldBulk, map[string]any{"r": req}, &created); err != nil {
		return fmt.Errorf("create held bulk change: %w", err)
	}
	deadline, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for op, started := created.CreateBulkChange, false; ; {
		if !started && op.Dispatch == "READY" && op.ContractDigest != "" {
			var out struct{ StartBulkChange operation }
			if err := rt.Session.Query(deadline, endpoint, startHeldBulk, map[string]any{"t": HarborpulseHoldBulk, "d": op.ContractDigest}, &out); err != nil {
				return fmt.Errorf("start held bulk change: %w", err)
			}
			started = true
		}
		if started && op.Progress.Posted == 1 {
			return nil
		}
		if op.Dispatch == "DISPATCHED" || op.Dispatch == "ABORTED" || op.Dispatch == "PAUSED" {
			return fmt.Errorf("held bulk change stopped at %s with %d applied lines", op.Dispatch, op.Progress.Posted)
		}
		select {
		case <-deadline.Done():
			return fmt.Errorf("held bulk change did not post (dispatch %s, applied %d): %w", op.Dispatch, op.Progress.Posted, deadline.Err())
		case <-time.After(time.Second):
		}
		var got struct{ BulkChange operation }
		if err := rt.Session.Query(deadline, endpoint, readHeldBulk, map[string]any{"t": HarborpulseHoldBulk}, &got); err != nil {
			return fmt.Errorf("read held bulk change: %w", err)
		}
		op = got.BulkChange
	}
}
