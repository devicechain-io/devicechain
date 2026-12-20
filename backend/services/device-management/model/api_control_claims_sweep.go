// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const (
	// controlClaimSweepBatchesPerTenant bounds what one pass marks for one tenant, so a
	// tenant with a long backlog of lapsed claims cannot hold the pass; the next continues.
	controlClaimSweepBatchesPerTenant = 4
	controlClaimSweepPassTimeout      = 45 * time.Second
	controlClaimSweepLockName         = "device-management-control-claim-sweep"

	// The two kinds of work a claims pass commits, the values of controlClaimsSwept's label.
	controlClaimSweptExpired  = "expired"
	controlClaimSweptRestored = "membership_restored"
)

// controlClaimsSwept counts what the claims pass did, by what it was. The pass itself (ran,
// skipped, failed, how long) is counted by the periodic task's own series,
// control_claim_sweep_passes_total. A rising membership_restored says a pod that does not
// count holds is still tearing held group versions down: during a rolling upgrade from the
// previous release that is expected, and after it nothing should move it.
var controlClaimsSwept = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "device_control_claims_swept_total",
	Help: "Work committed by the control-claims pass: lapsed claims marked expired, and held group versions whose torn-down membership was restored.",
}, []string{"result"})

func init() {
	// Both series exist at zero from startup, so a rate over them reads zero on a healthy
	// instance rather than nothing.
	controlClaimsSwept.WithLabelValues(controlClaimSweptExpired)
	controlClaimsSwept.WithLabelValues(controlClaimSweptRestored)
}

// recordControlClaimSweep files what one committed tenant pass did.
func recordControlClaimSweep(marked, restored int) {
	if marked > 0 {
		controlClaimsSwept.WithLabelValues(controlClaimSweptExpired).Add(float64(marked))
	}
	if restored > 0 {
		controlClaimsSwept.WithLabelValues(controlClaimSweptRestored).Add(float64(restored))
	}
}

// controlClaimSweepTenants names every tenant the claims pass has work for, and no other:
//
//   - a tenant with an unreleased GROUP-VERSION claim, lapsed or live. Its held versions have to
//     be re-asserted on every interval (see SweepExpiredControlClaims: a pod of the previous
//     release can tear a held version's membership down), so a live hold alone puts the tenant
//     on the list, every pass, for as long as the hold stands;
//   - a tenant with a lapsed claim nobody has marked, of any scope.
//
// An enforcing build also checks the standing of live principal holders.
//
// The list is every such tenant, in tenant order, ROTATED to start after the last tenant the
// previous pass visited: a pass that runs out of time before the end starts the next one where
// it stopped, so no tenant is starved by the ones before it. Only tenant ids cross scopes.
// Lapsed is judged on the database's clock, as the sweep itself judges it.
func (api *Api) controlClaimSweepTenants(ctx context.Context) ([]string, error) {
	system := core.WithSystemContext(ctx)
	now, err := fleetDBNow(api.RDB.DB(system))
	if err != nil {
		return nil, err
	}
	var tenants []string
	if err := api.RDB.DB(system).Model(&ControlClaim{}).
		Where("released_at IS NULL AND (scope_kind = ? OR lease_until <= ? OR (? AND holder_kind = ?))", string(ControlScopeGroupVersion), now.UTC(), attributeClaimsEnabled, ControlHolderPrincipal).
		Distinct("tenant_id").Order("tenant_id").Pluck("tenant_id", &tenants).Error; err != nil {
		return nil, err
	}
	if attributeClaimsEnabled {
		var outstanding []string
		if err := api.RDB.DB(system).Model(&holdIntent{}).Where("NOT reopened OR started_at < ?", now.UTC().Add(-holdRetention)).Distinct().Pluck("tenant_id", &outstanding).Error; err != nil {
			return nil, err
		}
		tenants = append(tenants, outstanding...)
	}
	sort.Strings(tenants) // the rotation below needs Go's order, whatever the database's collation
	tenants = slices.Compact(tenants)
	api.controlClaimSweepCursor.Lock()
	after := api.controlClaimSweepCursor.after
	api.controlClaimSweepCursor.Unlock()
	start := sort.SearchStrings(tenants, after)
	if start < len(tenants) && tenants[start] == after {
		start++
	}
	return append(append(make([]string, 0, len(tenants)), tenants[start:]...), tenants[:start]...), nil
}

// SweepAllExpiredControlClaims is the scheduled caller of SweepExpiredControlClaims. One pass
// runs the tenant's claims pass for EVERY tenant with an unreleased group-version claim or an
// unmarked lapsed claim: it marks lapsed claims EXPIRED (a bounded number of batches per
// tenant), lets go of the group versions they held, and restores the membership of a held
// group version that a pod of the previous release tore down.
//
// 🔴 It changes no verdict and refuses nothing. A claim stopped being live when its lease ran
// out; the pass only records that, and keeps what is still held resolvable.
//
// 🔴 A tenant's pass runs whatever the previous one returned. The store's sweep returns how many
// claims it MARKED, and a return of zero says nothing about whether it had membership to
// restore, so zero never skips a tenant or ends the pass: the only use of the count is to
// decide whether the same tenant has more lapsed claims to mark right now.
//
// A tenant whose locks are busy (ErrControlClaimsBusy) is counted as failed and met again by
// the next pass. Every replica schedules the task; on PostgreSQL the shared singleton primitive
// admits one pass at a time, and the claims lock makes an overlap safe if that lock's
// connection dies.
func (api *Api) SweepAllExpiredControlClaims(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, controlClaimSweepPassTimeout)
	defer cancel()
	pass := func() error {
		tenants, err := api.controlClaimSweepTenants(ctx)
		if err != nil {
			return err
		}
		failed := 0
		var lastErr error
		for _, tenant := range tenants {
			if err := ctx.Err(); err != nil {
				return err
			}
			tenantCtx := core.WithTenant(ctx, tenant)
			var tenantErr error
			for batch := 0; batch < controlClaimSweepBatchesPerTenant; batch++ {
				marked, err := api.SweepExpiredControlClaims(tenantCtx)
				if err != nil {
					tenantErr = err
					break
				}
				if marked < controlClaimSweepBatch {
					break // nothing more to MARK for this tenant now; the next tenant still runs
				}
			}
			if attributeClaimsEnabled {
				recovery := api.recoverHold(tenantCtx, "", false)
				tenantErr = errors.Join(tenantErr, recovery, api.pruneHolds(tenantCtx))
				if tenantErr == nil {
					if active, err := api.ControlEnforced(tenantCtx); err != nil {
						tenantErr = err
					} else if active {
						_, repair := api.restoreHeldGroupVersions(tenantCtx)
						tenantErr = errors.Join(repair, api.sweepControlHolders(tenantCtx))
					}
				}
			}
			if tenantErr != nil {
				failed++
				lastErr = tenantErr
			}
			api.controlClaimSweepCursor.Lock()
			api.controlClaimSweepCursor.after = tenant
			api.controlClaimSweepCursor.Unlock()
		}
		return core.PassResult(len(tenants), failed, lastErr)
	}
	if api.RDB.Database.Dialector.Name() != "postgres" {
		return pass() // SQLite exercises the pass; advisory locks are PostgreSQL-only.
	}
	return api.RDB.SingletonPass(ctx, controlClaimSweepLockName, pass)
}

type controlHolderChecker interface {
	ControlHoldAccess(context.Context, string, []string) (bool, error)
}

// Ask outside the claims lock. A hold token is a server-generated UUID.
// Recheck that exact live hold, holder and placement after the network call.
//
// One bad hold never shields the rest: a malformed holder, a failed answer or
// a failed conversion is recorded and the pass moves on to the next hold, so a
// revoked principal's hold later in the list is still converted. The tenant's
// pass then fails with every recorded error. Each (principal, anchors) pair is
// asked once per pass, whatever its answer, so many holds by one holder cost
// one call.
func (api *Api) sweepControlHolders(ctx context.Context) error {
	active, err := api.ControlEnforced(ctx)
	if err != nil || !active {
		return err
	}
	checker, ok := api.PrincipalStanding.(controlHolderChecker)
	if !ok {
		return errControlDeferred
	}
	placement := api.RDB.EvidencePlacementOf(ctx)
	db := api.RDB.DB(ctx)
	now, err := controlClaimNow(db)
	if err != nil {
		return err
	}
	var live []ControlClaim
	if err := db.Where("released_at IS NULL AND lease_until > ? AND holder_kind = ? AND purpose = ?", now, ControlHolderPrincipal, control.PurposeHold).Order("id").Limit(MaxLiveControlClaims).Find(&live).Error; err != nil {
		return err
	}
	type answer struct {
		allowed bool
		err     error
	}
	answers := make(map[string]answer)
	var failures []error
	for _, claim := range live {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		principal, ok := strings.CutPrefix(claim.HolderRef, control.WriterPrincipalPrefix)
		if !ok || principal == "" {
			failures = append(failures, fmt.Errorf("%w: hold %s has no principal holder", errControlDeferred, claim.Token))
			continue
		}
		key := fmt.Sprintf("%q%q", principal, []string(claim.ScopeAnchors))
		got, asked := answers[key]
		if !asked {
			ask, cancel := context.WithTimeout(ctx, FleetStandingTimeout)
			got.allowed, got.err = checker.ControlHoldAccess(ask, principal, claim.ScopeAnchors)
			cancel()
			answers[key] = got
		}
		if got.err != nil {
			if !asked {
				failures = append(failures, got.err)
			}
			continue
		}
		if got.allowed {
			continue
		}
		if !placement.Known || api.RDB.EvidencePlacementOf(ctx) != placement {
			// The tenant moved: no conversion on this placement is safe.
			return errors.Join(append(failures, errControlDeferred)...)
		}
		if _, err := api.convertControlHoldOnAccessLoss(ctx, claim.Token, principal); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
