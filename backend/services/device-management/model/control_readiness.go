// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"gorm.io/gorm"
)

func (api *Api) ControlReadiness(ctx context.Context, tenant string) (controljournal.ReadinessEvidence, error) {
	placement := api.RDB.EvidencePlacementOf(ctx)
	guard := controljournal.GuardContract{
		Schema: controljournal.DeviceManagement, Table: "entity_attributes",
		Trigger: "dc_enforce_control_write", Function: "dc_require_control_write",
		Source: schema.DeviceControlGuardFunctionSource, TriggerType: 31,
	}
	out, err := api.ControlJournal.ReadReadiness(ctx, tenant, guard,
		func(tx *gorm.DB, now time.Time, out *controljournal.ReadinessEvidence) error {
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
		return out, err
	}
	// A floor that cannot be read fails the evidence here, so it is reported against
	// device-management rather than surfacing as a mismatched floor on command-delivery.
	floor, err := api.ReadControlFloor(ctx)
	if err != nil {
		return out, err
	}
	if floor.Tenant != tenant {
		return out, controljournal.ErrStoreUnavailable
	}
	out.Floor = controljournal.FloorVersion(floor)
	if api.RDB.EvidencePlacementOf(ctx) != placement {
		return out, controljournal.ErrStoreUnavailable
	}
	return out, nil
}
