// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (ep *EventPersistenceWorker) claimLiveTrackedSource(ctx context.Context, tx *gorm.DB, event resolvedevent.ResolvedEvent) (bool, error) {
	if !ep.replayEnabled {
		return true, nil
	}
	return claimTrackedSource(ctx, tx, event)
}

func claimTrackedSource(ctx context.Context, tx *gorm.DB, event resolvedevent.ResolvedEvent) (bool, error) {
	if event.RecoverySource == "" || event.DeviceIncarnation == 0 ||
		event.SenderPrincipalKind == nil || *event.SenderPrincipalKind != resolvedevent.PrincipalKind_DEVICE_DIRECT {
		return true, nil
	}
	if _, ok := messaging.ReplaySourceRoute(event.RecoverySource); !ok {
		return false, fmt.Errorf("%w: invalid recovery source", ErrDeterministic)
	}
	if replayReadingCount(&event) == 0 {
		// Ordinary persistence can acknowledge an empty envelope without an
		// event row. That acknowledgement is not evidence of recovered history.
		return true, nil
	}
	return model.ClaimReplayReceipt(ctx, tx, event.DeviceIncarnation, event.RecoverySource, time.Now().UTC())
}

// replayWrite first arbitrates the parent on the same SQL keys as ordinary persistence.
// Only the winner writes children and anchors. PostgreSQL waits out a concurrent insert
// before returning a conflict, so a duplicate can always be verified under the tenant.
func (ep *EventPersistenceWorker) replayWrite(ctx context.Context, tx *gorm.DB, event resolvedevent.ResolvedEvent) (string, error) {
	base, err := ep.baseEvent(ctx, event)
	if err != nil {
		return "", fmt.Errorf("%w: invalid event identity: %v", ErrDeterministic, err)
	}
	if groupedType(event.EventType) {
		var rows model.EventRows
		if err := buildRows(base, event, &rows); err != nil {
			return "", err
		}
		if len(rows.Parents) == 0 {
			return "", errReplayIgnored
		}
	}
	// If this source had tracked authority, claim its receipt even when an exact or
	// alternate event key won first. A later decoder change must hit the same receipt.
	won, err := claimTrackedSource(ctx, tx, event)
	if err != nil {
		return "", err
	}
	if !won {
		return model.ReplayDuplicate, nil
	}
	if tenant, ok := core.TenantFromContext(ctx); ok {
		if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
			return "", err
		}
	}
	result := tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&base)
	if result.Error != nil {
		return "", result.Error
	}
	if result.RowsAffected == 0 {
		api := ep.Api.(*model.Api)
		exists, err := api.ReplayEventExists(ctx, tx, &base, event.AltId)
		if err != nil {
			return "", err
		}
		if exists {
			return model.ReplayDuplicate, nil
		}
		return "", fmt.Errorf("event identity conflict could not be verified")
	}
	// Recovery may have used the current graph to restore ordinary history.
	// Replayed anchors never count as evidence for a public share.
	event.Anchors = slices.Clone(event.Anchors)
	for i := range event.Anchors {
		event.Anchors[i].ShareOwnershipVerified = false
	}
	written, err := ep.writeEventWithParent(ctx, tx, base, event, true)
	if err != nil {
		return "", err
	}
	if written.Deduped && event.EventType == eventtype.StateChange {
		// The presence child has its own stable identity. Remove the new envelope
		// when that identity already belongs to an existing transition.
		if err := tx.WithContext(ctx).Where("event_id = ? AND occurred_time = ?", base.EventId, base.OccurredTime).
			Delete(&model.Event{}).Error; err != nil {
			return "", err
		}
		return model.ReplayDuplicate, nil
	}
	return model.ReplayReplayed, nil
}
