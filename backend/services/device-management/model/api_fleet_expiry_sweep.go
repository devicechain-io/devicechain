// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
)

const (
	fleetExpiryTenantsPerPass = 10
	fleetExpiryPassTimeout    = 45 * time.Second
	fleetExpirySweepLockName  = "device-management-fleet-expiry-sweep"
)

// fleetExpiryCursor is the last tenant a pass visited. Discovery resumes after it and wraps, so a
// tenant whose expiry keeps failing cannot hold one of the ten places in every pass. It lives in
// memory: a replica that takes the singleton over starts from the beginning, which costs one pass.
type fleetExpiryCursor struct {
	sync.Mutex
	after string
}

func fleetExpiryCandidates(db *gorm.DB, now time.Time) *gorm.DB {
	return db.Where("(("+fleetMaintenanceSQL()+") OR (("+fleetHandoffSQL+") AND dispatch = 'READY'))").
		Where("(dispatch = ? AND expires_at IS NOT NULL AND expires_at <= ?) OR (dispatch = ? AND created_at <= ?)",
			FleetDispatchReady, now, FleetDispatchPlanning, now.Add(-ledger.PlanningAbandonedAfter))
}

// A disabled process retires even unexpired permits. Use the same predicate
// for tenant discovery and the locked close. With no approved profile no permit can
// have started, and neither of them runs.
func (api *Api) expiredOutcomes(db *gorm.DB, now time.Time) *gorm.DB {
	if !api.OutcomePreview {
		return openOutcomes(db)
	}
	return openOutcomes(db).Where("expires_at <= ? OR lease_until <= ?", now, now)
}

// fleetExpiryTenants discovers at most ten tenants with due operations, after the cursor first and
// then wrapping to the beginning. Only tenant IDs cross scopes. Due is judged on the database's clock.
func (api *Api) fleetExpiryTenants(ctx context.Context) ([]string, error) {
	system := core.WithSystemContext(ctx)
	now, err := fleetDBNow(api.passDB(system))
	if err != nil {
		return nil, err
	}
	api.fleetExpiryCursor.Lock()
	after := api.fleetExpiryCursor.after
	api.fleetExpiryCursor.Unlock()
	discover := func(where string, limit int) ([]string, error) {
		// Explicit lists, snapshot plans and a stopped intent's waves are discovered separately and
		// merged, so a tenant holding only a stranded plan still gets its charge back.
		var tenants []string
		sources := []func(*gorm.DB, time.Time) *gorm.DB{fleetExpiryCandidates, fleetSnapshotPlanExpiryCandidates, intentStrandedWaves}
		if len(api.OutcomeProfiles) > 0 {
			sources = append(sources, api.expiredOutcomes)
		}
		for _, candidates := range sources {
			var found []string
			if err := candidates(api.passDB(system).Model(&FleetOperation{}), now).
				Where(where, after).Distinct("tenant_id").Order("tenant_id").Limit(limit).Pluck("tenant_id", &found).Error; err != nil {
				return nil, err
			}
			tenants = append(tenants, found...)
		}
		slices.Sort(tenants)
		tenants = slices.Compact(tenants)
		if len(tenants) > limit {
			tenants = tenants[:limit]
		}
		return tenants, nil
	}
	tenants, err := discover("tenant_id > ?", fleetExpiryTenantsPerPass)
	if err != nil {
		return nil, err
	}
	if len(tenants) < fleetExpiryTenantsPerPass && after != "" {
		wrapped, err := discover("tenant_id <= ?", fleetExpiryTenantsPerPass-len(tenants))
		if err != nil {
			return nil, err
		}
		tenants = append(tenants, wrapped...)
	}
	return tenants, nil
}

// SweepExpiredFleetOperations expires at most 100 operations for each of at most 10 tenants.
// It never drives RUNNING operations. Like the outbox sweeps it uses the shared nonblocking
// singleton primitive; the per-operation control fence also makes overlapping passes safe if
// the lock's connection dies. Shutdown cancels the pass, including lock waits and DB calls.
func (api *Api) SweepExpiredFleetOperations(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, fleetExpiryPassTimeout)
	defer cancel()
	pass := func(ctx context.Context) error {
		// Operation reads and transitions below use a fresh tenant context derived from the
		// original non-system context.
		tenants, err := api.fleetExpiryTenants(ctx)
		if err != nil {
			return err
		}
		failed := 0
		var lastErr error
		for _, tenant := range tenants {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := api.ExpireFleetOperations(core.WithTenant(ctx, tenant)); err != nil {
				failed++
				lastErr = err
			}
			api.fleetExpiryCursor.Lock()
			api.fleetExpiryCursor.after = tenant
			api.fleetExpiryCursor.Unlock()
		}
		return core.PassResult(len(tenants), failed, lastErr)
	}
	err := api.runSingletonPass(ctx, fleetExpirySweepLockName, pass)
	// Release the singleton session before reading the broker. Concurrent
	// readers serialize on the same permit and cursor as a confirmation.
	if len(api.OutcomeProfiles) == 0 || api.OutcomePreview && api.OutcomeObserver == nil {
		return err
	}
	tenants, discover := api.RDB.TenantsWithMatching(ctx, &OutcomeOffer{}, openOutcomes)
	if discover != nil {
		return errors.Join(err, discover)
	}
	_, sweep := core.ForEachTenant(ctx, tenants, func(ctx context.Context, _ string) error {
		if !api.OutcomePreview { // retire every permit now: the switch can come back on soon
			_, err := api.ExpireFleetOperations(ctx)
			return err
		}
		return api.sweepOutcomeResponses(ctx)
	})
	return errors.Join(err, sweep)
}

func (api *Api) sweepOutcomeResponses(ctx context.Context) error {
	var result error
	for after := ""; ; {
		rows, next, err := api.OutcomePermits(ctx, after)
		if err != nil {
			return errors.Join(result, err)
		}
		for _, row := range rows {
			if err := api.driveOutcome(ctx, *row.PermitId, false); err != nil && !errors.Is(err, errFleetClaimLost) {
				result = errors.Join(result, err)
			}
		}
		if next == "" {
			return result
		}
		after = next
	}
}
