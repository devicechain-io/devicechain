// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/eventenvelope"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

func hasReading(update model.ProjectionUpdate) bool {
	return len(update.Measurements) > 0 || len(update.Locations) > 0
}

// RecoverReading reapplies retained readings under the original tenant. The
// projection's incarnation and timestamp guards decide which writes still apply.
func (sp *StateProcessor) RecoverReading(ctx context.Context, d messaging.MaxDelivery) error {
	ctx, tenant, ok := messaging.TenantContextFromSubject(ctx, d.Original.Subject)
	if !ok {
		return nil
	}
	msg := messaging.Message{Subject: d.Original.Subject, Value: d.Original.Data,
		Headers: map[string]string{eventenvelope.HeaderName: d.Original.Header.Get(eventenvelope.HeaderName)}}
	units, marked, err := messaging.SplitEnvelope(msg, tenant, func(string) {}, nil)
	if err != nil {
		return nil // Invalid envelopes cannot be repaired.
	}
	if !marked {
		return sp.recoverReading(ctx, tenant, msg.Value)
	}
	var failed error
	for _, unit := range units {
		failed = errors.Join(failed, sp.recoverReading(ctx, tenant, unit.Msg.Value))
	}
	return failed
}

func (sp *StateProcessor) recoverReading(ctx context.Context, tenant string, value []byte) error {
	event, err := resolvedevent.UnmarshalResolvedEvent(value)
	if err != nil {
		return nil
	}
	update, err := ProjectionUpdateForEvent(tenant, event)
	if err != nil || !hasReading(update) {
		return nil
	}
	// An envelope or advisory can repeat work that already committed. Replay
	// time-ordered fields only. Drop counts are additive and identity labels
	// are assigned in arrival order.
	update.Dropped = nil
	update.Identity.ExternalId, update.Identity.Source = "", ""
	err = sp.Api.MergeProjectionEvent(ctx, update)
	if errors.Is(err, rdb.ErrTenantPurged) {
		return nil
	}
	return err
}
