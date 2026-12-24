// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"
	"sync"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
)

// ControlEffectInput is the effect a controlAdmission request asks about.
type ControlEffectInput struct {
	OriginClass string
	Kind        string
	Writer      *string
}

// ControlAdmissionInput is the controlAdmission request.
type ControlAdmissionInput struct {
	DeviceTokens []string
	PointKey     string
	Effect       ControlEffectInput
}

// ControlAdmissionResolver serves one coherent observation.
type ControlAdmissionResolver struct {
	enforced func() (bool, error)
	M        *model.ControlAdmissionEvidence
}

// ClaimGeneration is served as a decimal string: the generation is a 64-bit counter and a
// GraphQL Int would lose it. It is null for a caller that is shown only part of the tenant's
// claims, never "0": that would say the tenant has held no claim.
func (r *ControlAdmissionResolver) ClaimGeneration() *string {
	if !r.M.GenerationTold {
		return nil
	}
	generation := strconv.FormatInt(r.M.Generation, 10)
	return &generation
}

func (r *ControlAdmissionResolver) ObservedAt() string { return controlTime(r.M.At) }

func (r *ControlAdmissionResolver) Enforced() (bool, error) { return r.enforced() }

func (r *ControlAdmissionResolver) Entries() []*ControlAdmissionEntryResolver {
	out := make([]*ControlAdmissionEntryResolver, 0, len(r.M.Entries))
	for _, entry := range r.M.Entries {
		out = append(out, &ControlAdmissionEntryResolver{M: entry})
	}
	return out
}

// ControlAdmissionEntryResolver serves the answer for one device.
type ControlAdmissionEntryResolver struct {
	M model.ControlAdmissionEvidenceEntry
}

func controlOptional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (r *ControlAdmissionEntryResolver) DeviceToken() string { return r.M.DeviceToken }
func (r *ControlAdmissionEntryResolver) State() string       { return string(r.M.State) }

// Outcome is the raw outcome beside the code: without it MANUAL_OVER_HOLD is indistinguishable
// from an ordinary admission.
func (r *ControlAdmissionEntryResolver) Outcome() *string {
	return controlOptional(string(r.M.Outcome))
}
func (r *ControlAdmissionEntryResolver) WouldRefuseCode() *string { return controlOptional(r.M.Code) }
func (r *ControlAdmissionEntryResolver) ClaimToken() *string      { return controlOptional(r.M.ClaimToken) }

// ControlAdmission answers what admission would say about one effect on each named device.
// It is gated on device:read, the authority command-delivery's service client already holds,
// and admits a member with limited access: the store resolves the devices under the caller's
// own context, so one outside its part of the tenant reads as missing.
func (r *SchemaResolver) ControlAdmission(ctx context.Context, args struct {
	Input ControlAdmissionInput
}) (*ControlAdmissionResolver, error) {
	return r.controlAdmission(ctx, args.Input, false, false)
}

func (r *SchemaResolver) controlAdmission(ctx context.Context, input ControlAdmissionInput, includeCoverageEpoch, includeMembershipVersion bool) (*ControlAdmissionResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	evidence, err := r.GetApi(ctx).ControlAdmissionEvidenceFor(ctx, &model.ControlAdmissionRequest{
		IncludeCoverageEpoch:     includeCoverageEpoch,
		IncludeMembershipVersion: includeMembershipVersion,
		DeviceTokens:             input.DeviceTokens,
		PointKey:                 input.PointKey,
		OriginClass:              input.Effect.OriginClass,
		Kind:                     control.Kind(input.Effect.Kind),
		Writer:                   input.Effect.Writer,
	})
	if err != nil {
		return nil, err
	}
	return &ControlAdmissionResolver{M: evidence, enforced: sync.OnceValues(func() (bool, error) { return r.GetApi(ctx).ControlEnforced(ctx) })}, nil
}

// controlScopeStates reads the scope state of a set of claims once, and only when a request
// selects ControlClaim.scopeState: a claim read that does not ask for it pays nothing.
type controlScopeStates struct {
	once   sync.Once
	load   func() (map[string]model.ControlScopeState, error)
	states map[string]model.ControlScopeState
	err    error
}

func (s *controlScopeStates) of(token string) (string, error) {
	s.once.Do(func() { s.states, s.err = s.load() })
	if s.err != nil {
		return "", s.err
	}
	// A claim the read did not answer for is not known to resolve.
	if state, ok := s.states[token]; ok {
		return string(state), nil
	}
	return string(model.ControlScopeUnresolved), nil
}

// ScopeState is whether the claim's scope resolves to devices now. Reading it repairs nothing.
func (r *ControlClaimResolver) ScopeState() (string, error) {
	return r.scopeStates.of(r.M.Token)
}

type CommandControlEvidenceResolver struct {
	ControlAdmissionResolver
	failure control.Reason
}

func (r *CommandControlEvidenceResolver) Reason() *string { return controlOptional(string(r.failure)) }
func (r *CommandControlEvidenceResolver) ClaimGeneration() *string {
	if r.M == nil {
		return nil
	}
	return r.ControlAdmissionResolver.ClaimGeneration()
}

func (r *CommandControlEvidenceResolver) ObservedAt() *string {
	if r.M == nil {
		return nil
	}
	return controlOptional(controlTime(r.M.At))
}

func (r *CommandControlEvidenceResolver) FloorCoverageEpoch() *string {
	if r.M == nil {
		return nil
	}
	epoch := strconv.FormatInt(r.M.CoverageEpoch, 10)
	return &epoch
}

func (r *CommandControlEvidenceResolver) dispatch() *model.DispatchFacts {
	if r.M == nil {
		return nil
	}
	return r.M.Dispatch
}

func (r *CommandControlEvidenceResolver) DispatchClear() *bool {
	if d := r.dispatch(); d != nil {
		return d.Clear
	}
	return nil
}

func (r *CommandControlEvidenceResolver) DispatchFloor() *CommandControlFloorResolver {
	if d := r.dispatch(); d != nil && d.Floor != nil {
		return &CommandControlFloorResolver{floor: *d.Floor}
	}
	return nil
}

type CommandControlActivationResolver struct{ stamp control.PolicyStamp }

func (r *CommandControlActivationResolver) Epoch() string {
	return strconv.FormatInt(r.stamp.Epoch, 10)
}
func (r *CommandControlActivationResolver) Revision() string {
	return strconv.FormatInt(r.stamp.Revision, 10)
}

func (r *CommandControlEvidenceResolver) DispatchActivation() *CommandControlActivationResolver {
	if d := r.dispatch(); d != nil && d.Activation != nil {
		return &CommandControlActivationResolver{stamp: *d.Activation}
	}
	return nil
}

func (r *CommandControlEvidenceResolver) Entries() *[]*ControlAdmissionEntryResolver {
	if r.M == nil {
		return nil
	}
	entries := r.ControlAdmissionResolver.Entries()
	return &entries
}

func (r *ControlAdmissionEntryResolver) CoverageEpoch() *string {
	return controlOptional(r.M.CoverageEpoch)
}

func (r *ControlAdmissionEntryResolver) MembershipVersion() *string {
	return controlOptional(r.M.MembershipVersion)
}

func (r *ControlAdmissionEntryResolver) ValidUntil() *string {
	if r.M.ValidUntil.IsZero() {
		return nil
	}
	return controlOptional(controlTime(r.M.ValidUntil))
}

func (r *SchemaResolver) CommandControlEvidence(ctx context.Context, args struct {
	Input    ControlAdmissionInput
	Dispatch *bool
}) (*CommandControlEvidenceResolver, error) {
	if err := authorizeCommandEvidence(ctx); err != nil {
		return nil, err
	}
	result, err := r.controlAdmission(ctx, args.Input, true, args.Dispatch != nil && *args.Dispatch)
	if err == nil {
		return &CommandControlEvidenceResolver{ControlAdmissionResolver: *result}, nil
	}
	var unavailable *model.ControlAdmissionUnavailableError
	if !errors.As(err, &unavailable) {
		return nil, err
	}
	reason := controljournal.ClaimReadFailure(err).Reason
	if errors.Is(err, model.ErrControlProtocolUnsupported) {
		reason = control.ReasonUnsupportedProtocol
	}
	return &CommandControlEvidenceResolver{failure: reason}, nil
}

func authorizeCommandEvidence(ctx context.Context) error {
	if err := auth.AuthorizeService(ctx, auth.DeviceRead); err != nil {
		return err
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || auth.IsAgentOrigin(claims) || claims.Subject != "command-delivery" {
		return auth.ErrForbidden
	}
	return nil
}

type CommandControlFloorResolver struct{ floor control.ClaimFloor }

func (r *CommandControlFloorResolver) Presence() string { return r.floor.Presence }
func (r *CommandControlFloorResolver) Generation() string {
	return strconv.FormatInt(r.floor.Generation, 10)
}
func (r *CommandControlFloorResolver) CoverageEpoch() string {
	return strconv.FormatInt(r.floor.CoverageEpoch, 10)
}
func (r *CommandControlFloorResolver) ObservedAt() string { return controlTime(r.floor.ObservedAt) }
func (r *CommandControlFloorResolver) Group() int32       { return int32(r.floor.Group) }
func (r *CommandControlFloorResolver) Placement() string {
	return strconv.FormatUint(r.floor.Placement, 10)
}
func (r *CommandControlFloorResolver) Incarnation() string {
	return strconv.FormatInt(r.floor.Incarnation, 10)
}

func (r *SchemaResolver) CommandControlFloor(ctx context.Context) (*CommandControlFloorResolver, error) {
	if err := authorizeCommandEvidence(ctx); err != nil {
		return nil, err
	}
	floor, err := r.GetApi(ctx).ReadControlFloor(ctx)
	if err != nil {
		return nil, err
	}
	return &CommandControlFloorResolver{floor: floor}, nil
}
