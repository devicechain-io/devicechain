// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"strings"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// The intent observation seam answers read-only questions about the fleet. Digests, pages,
// intersections and configuration counts use internal/intentseam. Bulk-change preview, standing
// and readiness reuse the planner, standing check and start gate that a write would use.

// IntentSeamTarget is one frozen version of a dynamic device group.
type IntentSeamTarget = intentseam.Target

// ConfigurationKeyStateDigest answers what the members of a frozen group version hold for one
// configuration key, as one digest and counts.
func (api *Api) ConfigurationKeyStateDigest(ctx context.Context, t IntentSeamTarget, key string) (*intentseam.DigestAnswer, error) {
	return api.IntentSeam.Digest(ctx, api.RDB.DB(ctx), t, key)
}

// ConfigurationKeyStateCounts reads desired and last-reported counts for a published target
// in one snapshot. The observation is independent of the digest and plan paths.
func (api *Api) ConfigurationKeyStateCounts(ctx context.Context, spec intent.Spec, intentVersion int64, bound int) (*intentseam.CountAnswer, error) {
	return api.IntentSeam.Counts(ctx, api.RDB.DB(ctx), spec, intentVersion, bound, canonicalConfigurationValue)
}

// ConfigurationKeyState answers one keyset page of the same rows the digest covers.
func (api *Api) ConfigurationKeyState(ctx context.Context, t IntentSeamTarget, key string, afterID int64, limit int) (*intentseam.PageAnswer, error) {
	return api.IntentSeam.Page(ctx, api.RDB.DB(ctx), t, key, afterID, limit)
}

// GroupTargetsIntersect answers whether two frozen targets share a live device.
func (api *Api) GroupTargetsIntersect(ctx context.Context, a, b IntentSeamTarget) (*intentseam.IntersectAnswer, error) {
	return api.IntentSeam.Intersect(ctx, api.RDB.DB(ctx), a, b)
}

// PreviewIntentBulkChange plans the bulk change a set of drifted devices would get, with the
// same validation as a new plan, and writes nothing. It inherits every refusal of the
// normalizer unchanged: an empty list is INVALID_REQUEST, a list over the
// planner's byte bound INPUT_TOO_LARGE, over its line bound OPERATION_TOO_LARGE. The caller is
// expected never to earn one; they stay reachable so a later loosening of the planner shows.
// It runs as a seam statement: inside the seam's limiter, read-only, under PreviewTimeout.
func (api *Api) PreviewIntentBulkChange(ctx context.Context, kind string, configSet *FleetConfigSetIntent, deviceTokens []string) (*FleetPlan, error) {
	req := &FleetOperationCreateRequest{Kind: kind, ConfigSet: configSet, DeviceTokens: deviceTokens}
	n, err := normalizeFleetRequest(req)
	if err != nil {
		return nil, err
	}
	if err := n.validateNewIntent(req); err != nil {
		return nil, err
	}
	var plan *FleetPlan
	err = api.IntentSeam.Run(ctx, api.RDB.DB(ctx), intentseam.OpPreview, func(tx *gorm.DB) (bool, error) {
		var perr error
		plan, perr = planNormalizedOn(tx, n)
		return false, perr
	})
	if err != nil {
		return nil, err
	}
	return plan, nil
}

// ErrStandingPrincipalRequired refuses a standing question about nobody.
var ErrStandingPrincipalRequired = errors.New("a principal is required")

// BulkChangeGranteeStanding answers whether principal could run a bulk change now: whether it
// still holds device:write and fleet:operate in this tenant, by the same checker and deadline a
// running bulk change's lease uses. A nil answer means there is no answer (no checker wired, an
// error, a timeout, or a reply that did not mention the principal), and must never be read as
// either yes or no.
func (api *Api) BulkChangeGranteeStanding(ctx context.Context, principal string) (*bool, error) {
	if strings.TrimSpace(principal) == "" {
		return nil, ErrStandingPrincipalRequired
	}
	return api.principalHolds(ctx, principal, fleetStandingAuthorities), nil
}

// principalHolds asks whether principal holds every one of the authorities now. Nil is no answer, as
// BulkChangeGranteeStanding describes it.
func (api *Api) principalHolds(ctx context.Context, principal string, authorities []string) *bool {
	if api.PrincipalStanding == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, FleetStandingTimeout)
	defer cancel()
	answer, err := api.PrincipalStanding.PrincipalStanding(ctx, []string{principal}, authorities)
	if err != nil {
		return nil
	}
	if qualifies, present := answer[principal]; present {
		return &qualifies
	}
	return nil
}

// intentReadinessEnforcementStates and intentReadinessProtocolDefaults read the enforcing
// trigger's states and the marker defaults for the readiness answer; variables only so a test on a
// database with no catalog (the SQLite fixtures) can stand in for the catalog reads. The tenant
// probe is never replaced.
var (
	intentReadinessEnforcementStates = fleetOperationEnforcementStates
	intentReadinessProtocolDefaults  = fleetOperationProtocolDefaults
)

// IntentBulkChangeReadiness answers whether a config.set bulk change could start in the caller's
// tenant now, by the conditions start and resume check: this build executes config.set, the
// database enforces the device attribute writer protocol (the enforcing trigger enabled ALWAYS,
// as bulkChangeReadiness reports ENFORCED), no database-level or role-level default sets the
// writer-protocol marker (read by the activation check's own inspection, which refuses to post while
// one is set), and the tenant has no orphaned device attribute row (the start gate's own probe,
// scoped to the caller's tenant by the tenant callback).
//
// It runs as a seam statement, inside the seam's limiter, read-only, under ReadinessTimeout, so a
// SEAM_BUSY or SEAM_TIMEOUT refusal is returned as an error, as every seam statement returns it.
// A nil answer with no error means the facts could not be read (the catalog or the probe
// failed): there is no answer, and it must never be read as either ready or not ready.
//
// It is an observation, not the activation check: start and resume re-check under their own
// locks, so a stale true admits nothing.
func (api *Api) IntentBulkChangeReadiness(ctx context.Context) (*bool, error) {
	if api.IntentSeam == nil {
		return nil, errors.New("the intent observation seam is not wired")
	}
	var answer *bool
	err := api.IntentSeam.Run(ctx, api.RDB.DB(ctx), intentseam.OpReadiness, func(tx *gorm.DB) (bool, error) {
		var rerr error
		answer, rerr = intentBulkChangeReadinessFrom(
			ledger.Executable(FleetKindConfigSet),
			func() ([]string, error) { return intentReadinessEnforcementStates(tx) },
			func() (int64, error) { return intentReadinessProtocolDefaults(tx) },
			func() (bool, error) { return hasOrphanedDeviceAttributesOn(tx) },
		)
		return false, rerr
	})
	if err == nil {
		return answer, nil
	}
	var seamErr *intentseam.Error
	if errors.As(err, &seamErr) || ctx.Err() != nil {
		return nil, err
	}
	log.Warn().Err(err).Msg("Could not read the facts for the intent bulk-change readiness answer; answering no answer.")
	return nil, nil
}

// intentBulkChangeReadinessFrom decides the readiness answer from its four facts, asking for
// each only when the earlier ones have not already decided it no. An error reading a fact is
// returned as an error, never as an answer.
func intentBulkChangeReadinessFrom(executable bool, enforcement func() ([]string, error), defaults func() (int64, error), orphans func() (bool, error)) (*bool, error) {
	no := false
	if !executable {
		return &no, nil
	}
	states, err := enforcement()
	if err != nil {
		return nil, err
	}
	if fleetOperationEnforcementFromStates(states) != "ENFORCED" {
		return &no, nil
	}
	// A marker default leaves the trigger ENFORCED in the catalog and still switches the guard off,
	// and the activation check refuses on it; readiness must not say yes where activation says no.
	set, err := defaults()
	if err != nil {
		return nil, err
	}
	if set > 0 {
		return &no, nil
	}
	found, err := orphans()
	if err != nil {
		return nil, err
	}
	ready := !found
	return &ready, nil
}
