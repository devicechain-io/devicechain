// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only snapshot work can use the tier rate. Resolve before taking any
// permit locks. A failed refresh must not reuse a previous grant.
func (api *Api) fleetPacingCaps(ctx context.Context, op *FleetOperation, caps FleetCaps, scale bool) (FleetCaps, error) {
	if !scale {
		return caps, nil
	}
	caps.InstancePostsPerSecond = min(caps.InstancePostsPerSecond, ledger.InstancePostsPerSecond)
	caps.TenantPostsPerSecond = min(caps.TenantPostsPerSecond, ledger.TenantPostsPerSecond)
	if op.TargetKind == fleetTargetKindSnapshot {
		limits, err := api.FleetCeiling.Resolve(ctx, op.TenantId)
		if err != nil {
			return FleetCaps{}, err
		}
		caps.TenantPostsPerSecond = limits.AttemptsPerSecond
	}
	return caps, nil
}

type fleetPaceWindow struct {
	Scope       string
	TenantID    string
	WindowStart sql.NullTime
	Issued      int
}

func (w *fleetPaceWindow) remaining(now time.Time, limit int) int {
	if !w.WindowStart.Valid || !now.Before(w.WindowStart.Time.Add(time.Second)) {
		w.WindowStart = sql.NullTime{Time: now, Valid: true}
		w.Issued = 0
	}
	// A backwards database clock must not refill a spent shared budget.
	if w.WindowStart.Time.After(now) || w.Issued < 0 || limit <= w.Issued {
		return 0
	}
	return limit - w.Issued
}

// Lock in operation, tenant, instance order. The runtime lookup is tenant
// scoped even when a caller supplies another tenant's operation ID. Only
// the instance row is shared across tenants. No lock survives into posting.
// errFleetScaleModeChanged rolls a scale permit transaction back when the census that
// decided the pass's rule closed before the permits were charged.
var errFleetScaleModeChanged = errors.New("fleet scale pacing withdrawn during the pass")

func (api *Api) acquireFleetScalePermits(ctx context.Context, opID uint, target string, want, allowed int, caps FleetCaps, mode fleetScaleMode) (int, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return 0, core.ErrNoTenant
	}
	// Tier attempts and explicit-list attempts have independent tenant
	// allowances. Both must still fit the same aggregate instance window.
	scope := "tenant"
	if target == fleetTargetKindSnapshot {
		scope = "snapshot"
	}
	var granted int
	var op fleetPaceWindow
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var rt FleetOperationRuntime
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("operation_id", "pace_window_start", "pace_issued").
			Where("operation_id = ? AND tenant_id = ?", opID, tenant).First(&rt).Error; err != nil {
			return err
		}
		op.WindowStart, op.Issued = rt.PaceWindowStart, int(rt.PaceIssued)
		if err := tx.Exec(`INSERT INTO fleet_scale_pace_windows (scope, tenant_id)
			VALUES (?, ?), ('instance', '') ON CONFLICT (scope, tenant_id) DO NOTHING`, scope, tenant).Error; err != nil {
			return err
		}
		// Lock both owners in the same order as the insert. SQLite fixtures
		// have a single writer and do not support FOR UPDATE.
		q := `SELECT scope, tenant_id, window_start, issued FROM fleet_scale_pace_windows
			WHERE (scope = ? AND tenant_id = ?) OR (scope = 'instance' AND tenant_id = '')
			ORDER BY CASE WHEN scope = 'instance' THEN 1 ELSE 0 END`
		if tx.Dialector.Name() == "postgres" {
			q += " FOR UPDATE"
		}
		var windows []fleetPaceWindow
		if err := tx.Raw(q, scope, tenant).Scan(&windows).Error; err != nil {
			return err
		}
		if len(windows) != 2 {
			return gorm.ErrRecordNotFound
		}
		// Revalidate the pass's rule after every lock wait, before charging anything.
		if !mode.holds() {
			return errFleetScaleModeChanged
		}
		// Sample once after all lock waits, never from the caller's clock.
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		granted = max(0, min(want, fleetScaleBatch, op.remaining(now, allowed),
			windows[0].remaining(now, caps.TenantPostsPerSecond),
			windows[1].remaining(now, min(caps.InstancePostsPerSecond, ledger.InstancePostsPerSecond))))
		if granted == 0 {
			return nil
		}
		for _, w := range windows {
			res := tx.Exec(`UPDATE fleet_scale_pace_windows SET window_start = ?, issued = ?
				WHERE scope = ? AND tenant_id = ?`, w.WindowStart, w.Issued+granted, w.Scope, w.TenantID)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return errors.New("fleet permit window missing")
			}
		}
		res := tx.Model(&FleetOperationRuntime{}).Where("operation_id = ? AND tenant_id = ?", opID, tenant).
			Updates(map[string]any{"pace_window_start": op.WindowStart, "pace_issued": op.Issued + granted})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		// And once more before commit: a stalled clock read or update must not
		// commit a charge the census withdrew in the meantime.
		if !mode.holds() {
			return errFleetScaleModeChanged
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if fleetPermitHook != nil {
		fleetPermitHook(op.WindowStart.Time, granted)
	}
	return granted, nil
}
