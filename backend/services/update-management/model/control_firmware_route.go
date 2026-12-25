// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"gorm.io/gorm"
)

// FirmwareWithdrawn is a record that still refuses firmware work and proves nothing:
// a reopen began, or the tenant was moved or erased since the close.
const FirmwareWithdrawn = "WITHDRAWN"

// FirmwareRoute is what this store says about the context tenant's closure.
type FirmwareRoute struct {
	State string
	// Since is when a record that is not open was closed.
	Since time.Time
	// Closed is the manifest part, set only while the record is evidence.
	Closed *cj.RouteComponentEvidence
	// Floor is the tenant's erasure epoch, meaningful only with Closed.
	Floor int64
}

// ReadFirmwareRoute reads the record under the tenant lock that Close takes exclusively.
func (api *Api) ReadFirmwareRoute(ctx context.Context) (FirmwareRoute, error) {
	s := api.issuers()
	out := FirmwareRoute{State: FirmwareOpen}
	if !s.enabled {
		return out, nil // Nothing checks a record in this build.
	}
	k, err := s.capture(ctx)
	if err != nil {
		return FirmwareRoute{}, err
	}
	err = s.transaction(ctx, func(tx *gorm.DB) error {
		if _, err := s.locked(tx, k, false); err != nil {
			return err
		}
		var row FirmwareClosure
		if err := tx.Where("tenant_id = ?", k.TenantId).Limit(1).Find(&row).Error; err != nil {
			return err
		}
		if row.State != FirmwareClosed {
			return nil
		}
		out.Since = row.ClosedAt.UTC()
		if row.Withdrawn || !row.boundTo(k) {
			out.State = FirmwareWithdrawn
			return nil
		}
		out.State = FirmwareClosed
		// The newest registration of a live process is the writer floor of this closure.
		var boot issuerRegistration
		if err := tx.Where("NOT retired").Order("generation DESC").Limit(1).Find(&boot).Error; err != nil {
			return err
		}
		if boot.Generation <= 0 {
			return nil
		}
		digest := sha256.Sum256([]byte(fmt.Sprintf("firmware-closure/%q/%d/%d/%d/%d",
			row.TenantId, row.Generation, row.PlacementGroup, row.PlacementEpoch, row.ErasureEpoch)))
		out.Floor = row.ErasureEpoch
		out.Closed = &cj.RouteComponentEvidence{Route: "OTA", Part: "READY_TO_FENCE", Generation: row.Generation,
			Digest: digest[:], AdmissionGeneration: boot.Generation}
		return nil
	})
	if err != nil {
		return FirmwareRoute{}, err
	}
	return out, nil
}

// ControlFirmwareRoute runs one verb of user-management's route operation and reports
// the route as it left it. A note says why a close or a reopen did not happen yet.
func (api *Api) ControlFirmwareRoute(ctx context.Context, verb, actor, reason string) (route FirmwareRoute, note string, err error) {
	switch verb {
	case cj.RouteCheck:
	case cj.RouteClose:
		var draining *FirmwareDrainingError
		if _, err = api.CloseFirmware(ctx, actor, reason); errors.As(err, &draining) {
			note, err = draining.Error(), nil
		}
	case cj.RouteOpen:
		if _, err = api.ReopenFirmware(ctx, actor, reason); errors.Is(err, ErrFirmwareReopenFenced) {
			note, err = ErrFirmwareReopenFenced.Error(), nil
		}
	default:
		err = fmt.Errorf("unknown route verb %q", verb)
	}
	if err != nil {
		return FirmwareRoute{}, "", err
	}
	route, err = api.ReadFirmwareRoute(ctx)
	return route, note, err
}
