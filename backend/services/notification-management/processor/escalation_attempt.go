// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-notification-management/model"
)

type escalationDispatch struct {
	claim    *model.EscalationReservation
	firstAt  time.Time
	lost     bool
	checkErr error
}

func (d *escalationDispatch) canSend(ctx context.Context, api *model.Api) bool {
	if d.lost || ctx.Err() != nil {
		return false
	}
	owned, err := api.EscalationOwned(ctx, d.claim)
	if err != nil && waitDeliveryRetry(ctx, 1) {
		owned, err = api.EscalationOwned(ctx, d.claim)
	}
	if err != nil || ctx.Err() != nil {
		d.checkErr = errors.Join(err, ctx.Err())
		return false
	}
	d.lost = !owned
	return owned
}

func (n *PolicyNotifier) deadLetterEscalation(ctx context.Context, claim *model.EscalationReservation, state *model.NotificationState) error {
	sink := n.dead.Load()
	if sink == nil {
		return fmt.Errorf("dead-letter sink unavailable for alarm %q tier %d", state.AlarmToken, claim.Tier)
	}
	gate := &escalationDispatch{claim: claim}
	if !gate.canSend(ctx, n.api) {
		return gate.checkErr
	}
	if err := sink.Write(ctx, deadletter.Envelope{
		Kind: deadletter.KindNotification, Reason: deadletter.ReasonExhausted,
		Summary:    "An escalation tier exhausted its reservations before dispatch could be completed.",
		Detail:     fmt.Sprintf("tier %d, alarm cycle %s", claim.Tier, state.CycleRaisedAt.Time.UTC().Format(time.RFC3339Nano)),
		Attempts:   int(claim.Attempt),
		Reference:  state.AlarmToken,
		OccurredAt: n.clock().UTC(),
	}); err != nil {
		return err
	}
	return n.settleEscalation(ctx, claim, n.clock())
}

func (n *PolicyNotifier) settleEscalation(ctx context.Context, claim *model.EscalationReservation, at time.Time) error {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	return n.settle(wctx, func(c context.Context) error { return n.api.SettleEscalation(c, claim, at) })
}
