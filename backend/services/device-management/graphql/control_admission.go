// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strconv"
	"sync"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
)

// The served admission evidence (Preview): what control admission WOULD say about an effect.
//
// 🔴 EVIDENCE ONLY. Nothing in this file, and nothing that reads what it answers, refuses,
// delays or cancels a write, a command or a bulk change in this release. ControlAdmission
// .enforced answers control.Enforced, a build constant that is false.
//
// 🔴 A READ. The resolver hands the request to the store's evidence read and renders what it
// answers. It takes no lock, writes nothing and repairs nothing.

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
	M *model.ControlAdmissionEvidence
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

// Enforced is the build constant, never a stored or computed value.
func (r *ControlAdmissionResolver) Enforced() bool { return control.Enforced }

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
	if _, err := auth.AuthorizeScoped(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	evidence, err := r.GetApi(ctx).ControlAdmissionEvidenceFor(ctx, &model.ControlAdmissionRequest{
		DeviceTokens: args.Input.DeviceTokens,
		PointKey:     args.Input.PointKey,
		OriginClass:  args.Input.Effect.OriginClass,
		Kind:         control.Kind(args.Input.Effect.Kind),
		Writer:       args.Input.Effect.Writer,
	})
	if err != nil {
		return nil, err
	}
	return &ControlAdmissionResolver{M: evidence}, nil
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
