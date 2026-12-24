// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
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

// initializeCleanHistory is insert-only. Only an authenticated birth under
// qualified writers may call it. An exposure must survive in either order.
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

// applyTenantCreation runs after the owner has authenticated UM's restricted
// birth. Both closures and history commit together. The owner lock also joins
// HTTP pull, so a grant already in flight is visible before history is read.
func (api *Api) applyTenantCreation(ctx context.Context, op controljournal.OwnerOperation) (time.Time, error) {
	var observed time.Time
	routes := []string{RouteMarkCommandSent, RouteConfirmCommandDispatch}
	err := api.commandRouteTransaction(ctx, routes, true, func(tx *gorm.DB, now time.Time, key dispatchTenantEpoch) error {
		if key.tenant != op.TenantId || key.epoch != 0 || !now.Before(op.Deadline) {
			return errControlDeferred
		}
		// The placement generation is judged by CheckPlacement alone: on a single database the
		// physical generation is always 0 while the signed statement carries the placement
		// table's, and CheckPlacement already accepts that pair.
		if err := api.currentBinding(tx, op.ActivationBinding, now); err != nil {
			return err
		}
		if err := checkExternalHistory(tx); err != nil {
			return err
		}
		var history []externalRouteHistory
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", key.tenant).Limit(2).Find(&history).Error; err != nil {
			return err
		}
		if len(history) != 0 && (len(history) != 1 || history[0] != key.historyRow(externalClean)) {
			return errControlDeferred
		}
		for _, route := range routes {
			var row CommandRouteExclusion
			if err := lockCommandRouteRecord(tx, key, route, &row); err != nil {
				return err
			}
			if len(history) == 0 {
				if err := closeCommandRoute(route, controljournal.UserManagement, "restricted tenant creation")(tx, &row, now, key); err != nil {
					return err
				}
			} else if row.State != RouteClosed {
				return errControlDeferred
			}
			if err := settleCommandRoute(route)(tx, &row, now, key); err != nil {
				return err
			}
		}
		if len(history) == 0 {
			if err := initializeCleanHistory(tx, key); err != nil {
				return err
			}
		}
		at, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		observed = at.UTC().Truncate(time.Microsecond)
		if !at.Before(op.Deadline) {
			return errControlDeferred
		}
		return api.currentBinding(tx, op.ActivationBinding, at)
	})
	return observed, err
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
		// epoch zero. Revoke any possible CLEAN proof on this store without
		// ever weakening EXPOSED, and leave a row behind even when none exists
		// yet: an empty history reads as never exposed, so a birth that
		// follows would otherwise mark this tenant CLEAN.
		if err := tx.Model(&externalRouteHistory{}).Where("tenant_id = ? AND state = ?", tenant, externalClean).
			Updates(map[string]any{"state": externalUnknown, "generation": gorm.Expr("generation + 1")}).Error; err != nil {
			return err
		}
		unknown := externalRouteHistory{TenantId: tenant, State: externalUnknown, Generation: 1}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "tenant_id"}, {Name: "placement_group"}, {Name: "placement_epoch"}, {Name: "erasure_epoch"}},
			DoUpdates: clause.Assignments(map[string]any{
				"state":      gorm.Expr("CASE WHEN control_external_route_history.state = ? THEN ? ELSE ? END", externalExposed, externalExposed, externalUnknown),
				"generation": gorm.Expr("control_external_route_history.generation + 1"),
			}),
		}).Create(&unknown).Error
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
	row, err := externalHistory(tx, key)
	return row.State, err
}

func externalHistory(tx *gorm.DB, key dispatchTenantEpoch) (externalRouteHistory, error) {
	unknown := externalRouteHistory{State: externalUnknown}
	if !routeExclusionEnabled || !key.historyKnown() {
		return unknown, nil
	}
	var row externalRouteHistory
	// Zero is a real epoch/group. A struct predicate would omit it.
	result := tx.Where("tenant_id = ? AND placement_group = ? AND placement_epoch = ? AND erasure_epoch = ?",
		key.tenant, key.placement.Group, key.placement.Generation, key.epoch).Limit(1).Find(&row)
	if result.Error != nil || result.RowsAffected == 0 || row.Generation <= 0 {
		return unknown, result.Error
	}
	if row.State == externalClean && tx.Dialector.Name() == "postgres" {
		if err := checkExternalHistory(tx); err != nil {
			return unknown, err
		}
	}
	return row, nil
}

// cleanComponent names the one CLEAN row for an adapter. The row changes only by
// losing CLEAN, so its key and generation are what the digest commits to.
func (h externalRouteHistory) cleanComponent(route string) (controljournal.RouteComponentEvidence, error) {
	body, err := json.Marshal(h)
	sum := sha256.Sum256(body)
	return controljournal.RouteComponentEvidence{Route: route, Part: "CLEAN", Generation: h.Generation, Digest: sum[:]}, err
}

// Both entry points must be closed in this snapshot. Neither their SENT
// count nor a command response says an old grant has left an adapter.
// WriterBlocker includes final handoffs and retries. The coordinator also
// checks every other writer. Today's probe never claims that capability.
func adapterRouteEvidence(tx *gorm.DB, out *controljournal.ReadinessEvidence, key dispatchTenantEpoch, excluded map[string]CommandRouteExclusion) ([]controljournal.RouteComponentEvidence, error) {
	clear := false
	var history externalRouteHistory
	_, mark := excluded[RouteMarkCommandSent]
	_, confirm := excluded[RouteConfirmCommandDispatch]
	if routeExclusionEnabled && key.tenant == out.Tenant && mark && confirm &&
		out.WriterBlocker(controljournal.CommandDelivery) == "" {
		var err error
		if history, err = externalHistory(tx, key); err != nil {
			return nil, err
		}
		clear = history.State == externalClean
	}
	lorawan := false
	if clear {
		var err error
		lorawan, err = lorawanHistoryConsistent(tx, key.tenant)
		if err != nil {
			return nil, err
		}
	}
	var clean []controljournal.RouteComponentEvidence
	for _, adapter := range []struct {
		route    string
		excluded bool
	}{{"LORAWAN", lorawan}, {"LWM2M", clear}, {"SPARKPLUG", clear}} {
		out.Routes = append(out.Routes, controljournal.RouteEvidence{Route: adapter.route, Excluded: adapter.excluded})
		if adapter.excluded {
			c, err := history.cleanComponent(adapter.route)
			if err != nil {
				return nil, err
			}
			clean = append(clean, c)
		}
	}
	return clean, nil
}

// lorawanHistoryConsistent can only veto an otherwise qualified CLEAN
// history, in the same readiness snapshot. A server can keep a downlink
// across placement changes, even if tracking failed or the command is
// terminal. No queue receipt, expiry or local ACK proves all copies gone.
func lorawanHistoryConsistent(tx *gorm.DB, tenant string) (bool, error) {
	var conflict externalRouteHistory
	read := tx.Select("tenant_id").Where("tenant_id = ? AND state <> ?", tenant, externalClean).Limit(1).Find(&conflict)
	if read.Error != nil || read.RowsAffected != 0 {
		return false, read.Error
	}

	// Native adapter reservations do not participate in external history.
	// Only the broker site is qualified. A different or unidentifiable
	// attempt contradicts the sender proof, even HANDED_OFF (queued).
	// Use the stored request, never the current command or connector.
	attempt := "attempt::jsonb"
	if tx.Dialector.Name() == "sqlite" {
		attempt = "attempt"
	}
	var suspect dispatchReservation
	read = tx.Select("tenant_id").Where("tenant_id = ?", tenant).
		Where("COALESCE("+attempt+"->'Request'->>'Site', '') <> ? OR COALESCE("+attempt+"->'Request'->>'Transport', '') <> ?",
			handoff.SiteMQTT, handoff.MQTT).Limit(1).Find(&suspect)
	return read.RowsAffected == 0 && read.Error == nil, read.Error
}
