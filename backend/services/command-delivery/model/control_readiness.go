// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// buildCapability is what this build puts under a hold. A transport belongs in it once its
// every send, retry and outstanding grant is. An enforcing build sends over MQTT only, through
// a reservation. The adapters and HTTP pull are excluded per tenant instead. A build that does
// not enforce holds nothing, so no adapter's history counts as CLEAN there.
var buildCapability = capabilityOf(control.Enforced)

func capabilityOf(enforced bool) controljournal.ReadinessEvidence {
	out := controljournal.ReadinessEvidence{CanEnforce: enforced, Transports: []string{}}
	if enforced {
		out.Transports = append(out.Transports, string(handoff.MQTT))
	}
	return out
}

// ReadinessProbe says what this build can do. The probe, the full read, the release
// check and the owner's reread under its lock all use buildCapability, so they cannot disagree.
func ReadinessProbe(tenant string) controljournal.ReadinessEvidence {
	return withCapability(controljournal.ReadinessProbe(tenant))
}

func withCapability(e controljournal.ReadinessEvidence) controljournal.ReadinessEvidence {
	e.CanEnforce, e.Transports = buildCapability.CanEnforce, buildCapability.Transports
	return e
}

func (api *Api) ControlReadiness(ctx context.Context, tenant string) (controljournal.ReadinessEvidence, error) {
	guard := dispatchGuardV118()
	placement := api.RDB.EvidencePlacementOf(ctx)
	stage := "journal"
	out, err := api.ControlJournal.ReadReadiness(ctx, tenant, guard,
		func(tx *gorm.DB, now time.Time, out *controljournal.ReadinessEvidence) error {
			*out = withCapability(*out)
			// The shared reader still inspects the frozen bridge. Only the
			// complete successor qualifies this owner in the same snapshot.
			var err error
			stage = "guard"
			out.Guard, err = controljournal.SuccessorGuardState(tx, controljournal.CommandDelivery,
				commandGuardTriggers, inspectHandoffGuard(tx))
			if err != nil {
				return err
			}
			stage = "dispatch_idle"
			idle, err := dispatchIdle(tx, tenant)
			if err != nil || !idle {
				return errors.Join(errControlDeferred, err)
			}
			stage = "paths"
			for _, path := range []struct {
				stage    controljournal.Stage
				baseline string
			}{
				{controljournal.StageCommandEnqueue, controljournal.BaselineCommitted},
				{controljournal.StageCampaignFiring, string(ElementDispatched)},
				{controljournal.StageCommandDispatch, controljournal.BaselineCommitted},
			} {
				found, err := controljournal.ObservedPath(tx, tenant, now, path.stage, "", path.baseline)
				if err != nil {
					return err
				}
				if found {
					out.Paths = append(out.Paths, string(path.stage))
				}
			}
			stage = "incarnation"
			incarnation, err := controljournal.EvidenceIncarnation(tx, tenant, now)
			if err != nil {
				return err
			}
			stage = "floor"
			key := dispatchEpoch(tenant, placement, incarnation)
			// Readiness is observational and must not depend on renewal.
			var route controljournal.EvidenceRoute
			if control.Enforced {
				route, err = controljournal.FloorRoute(ctx, controljournal.CommandDelivery, tenant, key.epoch, placement, now)
			} else {
				route, err = api.floorRoute(ctx, tx, key)
			}
			if err != nil {
				return err
			}
			key.pin = route.Pin
			var floor commandControlFloor
			err = floorAt(tx.Where("tenant_id = ?", tenant), key).Take(&floor).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			out.Floor = controljournal.FloorVersion(control.ClaimFloor{
				Tenant: floor.TenantId, Group: placement.Group, Placement: route.Live,
				Incarnation: floor.SourceEpoch, Presence: floor.Presence, Generation: floor.Generation,
				CoverageEpoch: floor.CoverageEpoch, ObservedAt: floor.ObservedAt,
			})
			out.FloorCurrent = readinessFloorCurrent(floor, now) && (route.Floors == nil || floor.SourceEpoch == route.Floors.Device)
			stage = "routes"
			stored := key
			stored.placement = controljournal.StoredPlacement(placement, route.Pin)
			if err := commandRouteEvidence(tx, out, stored); err != nil {
				return err
			}
			stage = "verdicts"
			out.VerdictsCurrent, err = readinessVerdicts(tx, key, floor, now)
			if err == nil {
				stage = "commit"
			}
			return err
		})
	if err == nil && api.RDB.EvidencePlacementOf(ctx) != placement {
		stage = "placement_changed"
		err = controljournal.ErrStoreUnavailable
	}
	if err != nil {
		// The census collapses full-read errors into a missing-evidence blocker.
		// Log the class so the drill can report the cause without database details.
		class := "other"
		switch {
		case errors.Is(err, controljournal.ErrReadinessBusy):
			class = "journal_busy"
		case errors.Is(err, context.DeadlineExceeded):
			class = "deadline_exceeded"
		case errors.Is(err, context.Canceled):
			class = "canceled"
		case rdb.SQLState(err) != "":
			class = "postgres_" + rdb.SQLState(err)
		case errors.Is(err, errControlDeferred):
			class = "control_deferred"
		case errors.Is(err, controljournal.ErrStoreUnavailable):
			class = "store_unavailable"
		}
		log.Warn().Str("stage", stage).Str("readiness_error", class).Msg("Claim readiness evidence unavailable")
	}
	return out, err
}

// CheckRelease proves this store's part of a release before it is renewed.
func (api *Api) CheckRelease(ctx context.Context) error {
	placement := api.RDB.EvidencePlacementOf(ctx)
	return api.ControlJournal.CheckRelease(ctx, controljournal.CommandDelivery, commandGuardTriggers, inspectReleaseCatalog,
		func(tx *gorm.DB, now time.Time, out *controljournal.ReadinessEvidence) error {
			tx = tx.WithContext(context.WithValue(tx.Statement.Context, checkedCatalogKey{}, true))
			*out = withCapability(*out)
			incarnation, err := controljournal.EvidenceIncarnation(tx, out.Tenant, now)
			if err != nil {
				return err
			}
			key := dispatchEpoch(out.Tenant, placement, incarnation)
			route, err := controljournal.FloorRoute(ctx, controljournal.CommandDelivery, out.Tenant, key.epoch, placement, now)
			if err != nil {
				return err
			}
			key.pin, key.placement = route.Pin, controljournal.StoredPlacement(placement, route.Pin)
			return commandRouteEvidence(tx, out, key)
		})
}

// inspectReleaseCatalog covers the guard and every table commandRouteEvidence would inspect.
func inspectReleaseCatalog(tx *gorm.DB) error {
	tx, _, err := writerCatalogPass(tx)
	if err != nil {
		return err
	}
	for _, check := range []func(*gorm.DB) error{inspectHandoffGuard, CheckControlRouteExclusions, checkHTTPPullExclusions, checkExternalHistory} {
		if err := check(tx); err != nil {
			return err
		}
	}
	return nil
}

// commandGuardTriggers are the triggers inspectHandoffGuard requires.
var commandGuardTriggers = []string{"dc_enforce_dispatch_control", "dc_enforce_dispatch_control_v2",
	"dc_lock_dispatch_coverage", "dc_require_control_batch_enqueue", "dc_require_control_enqueue", "count_usage_commands",
	"dc_protect_gate", "dc_protect_attempt"}

func readinessFloorCurrent(floor commandControlFloor, now time.Time) bool {
	// Both stamps come from other clocks (the floor worker's pod and DM's store), so
	// they may sit up to ReadinessClockSkew ahead of this store's statement time.
	ahead := now.Add(controljournal.ReadinessClockSkew)
	return floor.SyncedAt != nil && !floor.SyncedAt.After(ahead) &&
		now.Sub(*floor.SyncedAt) < dispatchFloorFreshness && !floor.ObservedAt.After(ahead) &&
		now.Sub(floor.ObservedAt) < dispatchFloorFreshness
}

var errReadinessVerdict = errors.New("missing or stale command verdict")

func readinessVerdicts(tx *gorm.DB, key dispatchTenantEpoch, floor commandControlFloor, now time.Time) (bool, error) {
	active := []string{CommandQueued.String(), CommandHeld.String(), CommandParked.String(), CommandSent.String()}
	// Membership can change without advancing the tenant floor. As in dispatch,
	// all points on a device must agree, even across command batches.
	type coverage struct {
		version control.DeviceCoverageVersion
		hash    string
	}
	devices := make(map[string]coverage)
	var commands []Command
	err := tx.Select("id", "token", "created_at", "device_token", "name", "status", "dispatch_nonce",
		"origin_class", "control_kind", "control_writer", "batch_id").
		Where("tenant_id = ? AND status IN ?", key.tenant, active).
		FindInBatches(&commands, 128, func(_ *gorm.DB, _ int) error {
			ids := make([]uint, 0, len(commands))
			for _, cmd := range commands {
				ids = append(ids, cmd.ID)
			}
			var rows []commandControlVerdict
			if err := floorAt(tx.Where("tenant_id = ? AND command_id IN ?", key.tenant, ids), key).Find(&rows).Error; err != nil {
				return err
			}
			verdicts := make(map[uint]commandControlVerdict, len(rows))
			for _, verdict := range rows {
				verdicts[verdict.CommandId] = verdict
			}
			for _, cmd := range commands {
				v := verdicts[cmd.ID]
				if !currentReadinessVerdict(v, &cmd, floor, now) {
					return errReadinessVerdict
				}
				stamp := coverage{*v.Decision.DeviceCoverage, v.Decision.CoverageEpoch}
				if prior, ok := devices[cmd.DeviceToken]; ok && prior != stamp {
					return errReadinessVerdict
				}
				devices[cmd.DeviceToken] = stamp
			}
			return nil
		}).Error
	if errors.Is(err, errReadinessVerdict) {
		return false, nil
	}
	return err == nil, err
}

func currentReadinessVerdict(v commandControlVerdict, cmd *Command, floor commandControlFloor, now time.Time) bool {
	if floor.TenantId == "" || v.TenantId != floor.TenantId || v.PlacementEpoch != floor.PlacementEpoch ||
		v.Incarnation != floor.Incarnation || v.Status != cmd.Status || v.DispatchNonce != cmd.DispatchNonce ||
		!v.matchesEffect(cmd) || !v.matchesFloor(floor) || !v.RefreshAfter.After(now) {
		return false
	}
	// A refresh schedule cannot extend the decision's own lifetime or
	// certify a payload copied from an earlier floor. PostgreSQL stores
	// the read timestamp at microsecond precision.
	return currentControlDecision(v.Decision, v.ReadAt, floor, now)
}

func currentControlDecision(d control.Decision, readAt time.Time, floor commandControlFloor, now time.Time) bool {
	if d.ObservedAt == nil || d.ObservedAt.UnixMicro() != readAt.UnixMicro() ||
		d.ObservedAt.After(now.Add(controljournal.ReadinessClockSkew)) || now.Sub(*d.ObservedAt) >= dispatchVerdictFreshness ||
		d.ValidUntil == nil || !d.ValidUntil.After(now) || !d.ValidUntil.After(*d.ObservedAt) ||
		d.Generation == nil || *d.Generation != floor.Generation ||
		d.FloorCoverageEpoch == nil || *d.FloorCoverageEpoch != floor.CoverageEpoch ||
		d.DeviceCoverage == nil || d.DeviceCoverage.Device == 0 || d.DeviceCoverage.Generation < 0 || d.CoverageEpoch == "" {
		return false
	}
	switch d.Result {
	case control.OutcomeAdmitted, control.OutcomeManualOverHold, control.OutcomeWouldRefuse:
		return true
	default:
		return false
	}
}

// Use the command rows in the owner's full readiness snapshot. A retained
// SENT nonce is actionable even if a previous adapter disconnected. The
// absence of a row cannot disprove a claim already returned in a response.
func commandRouteEvidence(tx *gorm.DB, out *controljournal.ReadinessEvidence, key dispatchTenantEpoch) error {
	excluded, err := excludedCommandRoutes(tx, key)
	if err != nil {
		return err
	}
	var proven []controljournal.RouteComponentEvidence
	for _, check := range []struct {
		route, operation string
		statuses         []string
	}{
		{"MARK_COMMAND_SENT", "markCommandSent", claimableStatusStrings()},
		{"CONFIRM_COMMAND_DISPATCH", "confirmCommandDispatch", []string{CommandSent.String()}},
	} {
		// A closed route is refused for this tenant. What it handed out earlier
		// has settled, and nothing can take another command through it.
		if closure, ok := excluded[check.route]; ok {
			proven = append(proven, closure.component("CLOSED"))
			out.Routes = append(out.Routes, controljournal.RouteEvidence{Route: check.route, Excluded: true})
			continue
		}
		subject, err := controljournal.RouteSubject("command:claim ("+check.operation+"), commands it can take",
			tx.Model(&Command{}).Where("tenant_id = ? AND status IN ?", out.Tenant, check.statuses))
		if err != nil {
			return err
		}
		if subject != "" {
			out.Routes = append(out.Routes, controljournal.RouteEvidence{Route: check.route, Subject: subject})
		}
	}
	if routeExclusionEnabled {
		evidence, closure, err := httpPullEvidence(tx, key)
		if err != nil {
			return err
		}
		out.Routes = append(out.Routes, evidence)
		if closure != nil {
			proven = append(proven, closure.component("CLAIMS_CLOSED"), closure.component("RESPONSES_CLEAR"))
		}
	}
	clean, err := adapterRouteEvidence(tx, out, key, excluded)
	if err != nil {
		return err
	}
	return out.ProveComponents(tx, controljournal.CommandDelivery, append(proven, clean...)...)
}
