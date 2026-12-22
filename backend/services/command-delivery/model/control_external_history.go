// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"math"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	externalUnknown = "UNKNOWN"
	externalClean   = "CLEAN"
	externalExposed = "EXPOSED"
)

// The completed local purge epoch distinguishes uses of a tenant token. As
// with dispatch evidence, this assumes monotonic purge epochs per token.
// The signed activation binding will also have to prove the UM incarnation.
type externalRouteHistory struct {
	TenantId       string `gorm:"primaryKey;size:128"`
	PlacementGroup int64  `gorm:"primaryKey;autoIncrement:false"`
	PlacementEpoch int64  `gorm:"primaryKey;autoIncrement:false"`
	ErasureEpoch   int64  `gorm:"primaryKey;autoIncrement:false"`
	State          string `gorm:"size:16;not null"`
	Generation     int64  `gorm:"not null"`
}

func (externalRouteHistory) TableName() string { return "control_external_route_history" }
func (externalRouteHistory) AuditExempt() bool { return true }

func (k dispatchTenantEpoch) historyKnown() bool {
	return k.tenant != "" && k.known && k.epoch >= 0 && k.placement.Known &&
		k.placement.Group >= 0 && k.placement.Generation <= math.MaxInt64
}

func (k dispatchTenantEpoch) historyRow(state string) externalRouteHistory {
	return externalRouteHistory{
		TenantId: k.tenant, PlacementGroup: int64(k.placement.Group),
		PlacementEpoch: int64(k.placement.Generation), ErasureEpoch: k.epoch,
		State: state, Generation: 1,
	}
}

// initializeCleanHistory is reserved for a future tenant creation transaction
// that proves qualified writers and no grants from the very first generation.
// UM must guarantee monotonic purge epochs per token before that can ship.
// Never call from claim, closure, settlement, migration or tenant discovery.
// Insert only: a concurrent exposure wins in either order.
func initializeCleanHistory(tx *gorm.DB, key dispatchTenantEpoch) error {
	if !routeExclusionEnabled {
		return ErrCommandRouteClosureUnavailable
	}
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok || tenant != key.tenant || core.IsSystemContext(tx.Statement.Context) || !key.historyKnown() {
		return errControlDeferred
	}
	row := key.historyRow(externalClean)
	return tx.Create(&row).Error
}

// recordExternalGrant participates in the winning UPDATE's transaction. The
// fence callback on that UPDATE supplied the epoch. No lookup after the fact
// can safely assign this grant to another incarnation.
func (api *Api) recordExternalGrant(tx *gorm.DB, capture *dispatchCapture) error {
	ctx := tx.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return errControlDeferred
	}
	var key dispatchTenantEpoch
	if capture.incarnation != nil {
		key = dispatchEpoch(tenant, capture.placement, *capture.incarnation)
	}
	if !key.historyKnown() || api.RDB.EvidencePlacementOf(ctx) != capture.placement {
		// A missing capture (e.g. a memoized fence read) must never mean
		// epoch zero. Leave absence UNKNOWN and revoke any possible CLEAN
		// proof on this store without ever weakening EXPOSED.
		return tx.Model(&externalRouteHistory{}).Where("tenant_id = ? AND state = ?", tenant, externalClean).
			Updates(map[string]any{"state": externalUnknown, "generation": gorm.Expr("generation + 1")}).Error
	}
	row := key.historyRow(externalExposed)
	result := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "placement_group"}, {Name: "placement_epoch"}, {Name: "erasure_epoch"}},
		DoUpdates: clause.Assignments(map[string]any{
			"state": externalExposed, "generation": gorm.Expr("control_external_route_history.generation + 1"),
		}),
	}).Create(&row)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errControlDeferred
	}
	return nil
}

func externalHistoryState(tx *gorm.DB, key dispatchTenantEpoch) (string, error) {
	if !routeExclusionEnabled || !key.historyKnown() {
		return externalUnknown, nil
	}
	var row externalRouteHistory
	// Zero is a real epoch/group. A struct predicate would omit it.
	result := tx.Where("tenant_id = ? AND placement_group = ? AND placement_epoch = ? AND erasure_epoch = ?",
		key.tenant, key.placement.Group, key.placement.Generation, key.epoch).Limit(1).Find(&row)
	if result.Error != nil || result.RowsAffected == 0 || row.Generation <= 0 {
		return externalUnknown, result.Error
	}
	if row.State == externalClean && tx.Dialector.Name() == "postgres" {
		if err := checkExternalHistory(tx); err != nil {
			return externalUnknown, err
		}
	}
	return row.State, nil
}

// Both entry points must be closed in this snapshot. Neither their SENT
// count nor a command response says an old grant has left an adapter.
// WriterBlocker includes final handoffs and retries. The coordinator also
// checks every other writer. Today's probe never claims that capability.
func adapterRouteEvidence(tx *gorm.DB, out *controljournal.ReadinessEvidence, key dispatchTenantEpoch, excluded map[string]bool) error {
	clear := false
	if routeExclusionEnabled && key.tenant == out.Tenant && excluded[RouteMarkCommandSent] &&
		excluded[RouteConfirmCommandDispatch] && out.WriterBlocker(controljournal.CommandDelivery) == "" {
		state, err := externalHistoryState(tx, key)
		if err != nil {
			return err
		}
		clear = state == externalClean
	}
	for _, route := range []string{"LORAWAN", "LWM2M", "SPARKPLUG"} {
		out.Routes = append(out.Routes, controljournal.RouteEvidence{Route: route, Excluded: clear})
	}
	return nil
}
