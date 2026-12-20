// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// deviceGuardTriggers are the triggers schema.CheckControlGuardV20 requires.
var deviceGuardTriggers = []string{"dc_enforce_control_write", "dc_enforce_attr_protocol", "dc_enforce_attr_protocol_origin",
	schema.ControlConfigurationGuardTrigger}

func (api *Api) ControlReadiness(ctx context.Context, tenant string) (controljournal.ReadinessEvidence, error) {
	placement := api.RDB.EvidencePlacementOf(ctx)
	guard := schema.DeviceGuardV118()
	var incarnation rdb.TenantIncarnation
	out, err := api.ControlJournal.ReadReadiness(ctx, tenant, guard,
		func(tx *gorm.DB, now time.Time, out *controljournal.ReadinessEvidence) error {
			out.CanEnforce = control.Enforced
			var err error
			out.Guard, err = controljournal.SuccessorGuardState(tx, controljournal.DeviceManagement,
				deviceGuardTriggers, schema.CheckControlGuardV20(tx))
			if err != nil {
				return err
			}
			incarnation, err = controljournal.EvidenceIncarnation(tx, tenant, now)
			if err != nil {
				return err
			}
			for _, path := range []struct {
				kind control.Kind
				name string
			}{{control.KindDirect, controljournal.SharedAttribute}, {control.KindBulk, controljournal.BulkAttribute}} {
				found, err := controljournal.ObservedPath(tx, tenant, now, controljournal.StageAttributeObservation, path.kind, controljournal.BaselineCommitted)
				if err != nil {
					return err
				}
				if found {
					out.Paths = append(out.Paths, path.name)
				}
			}
			return nil
		})
	if err != nil {
		return out, readinessFailure("journal", err)
	}
	return api.finishControlReadiness(ctx, out, placement, incarnation)
}

func (api *Api) finishControlReadiness(ctx context.Context, out controljournal.ReadinessEvidence,
	placement rdb.EvidencePlacement, incarnation rdb.TenantIncarnation,
) (controljournal.ReadinessEvidence, error) {
	// The relay and command-delivery's corrective sync can occupy both slots.
	// Retry only a refusal before SQL starts. Allow 100ms for contention within
	// the 900ms probe (500ms journal budget and 250ms for the floor transaction).
	floor, err := api.ReadControlFloor(ctx)
	for retry := 0; errors.Is(err, errCommandEvidenceBusy) && retry < 10; retry++ {
		select {
		case <-ctx.Done():
			return out, readinessFailure("floor", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
		floor, err = api.ReadControlFloor(ctx)
	}
	if err != nil {
		return out, readinessFailure("floor", err)
	}
	if !matchesReadinessFloor(floor, out.Tenant, placement, incarnation) {
		return out, readinessFailure("floor_mismatch", controljournal.ErrStoreUnavailable)
	}
	if api.RDB.EvidencePlacementOf(ctx) != placement {
		return out, readinessFailure("placement_changed", controljournal.ErrStoreUnavailable)
	}
	out.Floor = controljournal.FloorVersion(floor)
	return out, nil
}

// Keep database details out of the drill output and preserve the resolver error.
func readinessFailure(stage string, err error) error {
	class := "other"
	switch {
	case errors.Is(err, errCommandEvidenceBusy):
		class = "command_evidence_busy"
	case errors.Is(err, controljournal.ErrReadinessBusy):
		class = "journal_busy"
	case errors.Is(err, context.DeadlineExceeded):
		class = "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		class = "canceled"
	case errors.Is(err, controljournal.ErrStoreUnavailable):
		class = "store_unavailable"
	default:
		if state := rdb.SQLState(err); state != "" {
			class = "postgres_" + state
		}
	}
	log.Warn().Str("stage", stage).Str("readiness_error", class).Msg("Claim readiness evidence unavailable")
	return err
}

// The primary floor and the journal use separate transactions. A purge or
// placement change between them invalidates the combined observation.
func matchesReadinessFloor(f control.ClaimFloor, tenant string, p rdb.EvidencePlacement, incarnation rdb.TenantIncarnation) bool {
	var epoch int64
	if !incarnation.Epoch.IsZero() {
		epoch = incarnation.Epoch.UnixMicro()
	}
	return p.Known && incarnation.Known && f.Valid() && f.Tenant == tenant &&
		f.Group == p.Group && f.Placement == p.Generation && f.Incarnation == epoch
}
