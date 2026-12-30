// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/devicechain-io/dc-ai-inference/model"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
)

// Bounds are the configured per-call limits the resolver bakes into every provider it
// builds and exposes to the mutation layer. They come from the fail-closed service
// config (ADR-056 §4) so a caller cannot widen them.
type Bounds struct {
	// MaxOutputTokens caps the provider's generated output for a single call.
	MaxOutputTokens int
	// MaxPromptBytes caps an inbound prompt (+ system) — enforced by ValidatePrompt.
	MaxPromptBytes int
	// Timeout bounds a single provider call (applied as a context deadline).
	Timeout time.Duration
}

// Resolver turns an inference request into a ready-to-call Provider only after every
// fail-closed gate passes. It is the ONE place external routing is authorized; there
// is no path around it that reaches a Provider. It owns the menu resolution, the
// external-routing consent gate, the rate ceiling, the key resolution, and provider
// construction.
type Resolver struct {
	api    *model.Api
	facts  TenantFactsReader
	rate   RateGate
	bounds Bounds
	client *http.Client
}

// NewResolver builds a resolver over the provider store (for the grant tables + the
// secret store), the tenant-facts reader (fail-closed), the per-tenant rate gate, the
// configured bounds, and an optional HTTP client (nil ⇒ the package default). facts
// must be non-nil — main injects a deny-all reader when service-to-service auth is
// unconfigured, so the cascade never dereferences a nil reader and external routing
// stays denied. A nil rate gate leaves calls unmetered and is for tests only; main
// always wires one, since the platform default is itself a limit.
func NewResolver(api *model.Api, facts TenantFactsReader, rate RateGate, bounds Bounds, client *http.Client) *Resolver {
	if facts == nil {
		// Enforce the documented invariant fail-closed rather than deferring to a nil
		// dereference on the first tenant resolution: a nil reader denies everything.
		facts = NewDeniedTenantFactsReader("no tenant-facts reader configured")
	}
	return &Resolver{api: api, facts: facts, rate: rate, bounds: bounds, client: client}
}

// Resolved is a built provider plus the identity of the row it came from, so the
// mutation can report which provider answered without re-reading it.
type Resolved struct {
	Provider Provider
	// Token is the provider row's token (returned on the inference result).
	Token string
	// Kind is the provider kind (for observability).
	Kind string
}

// InferenceTimeout is the configured per-call deadline; the mutation applies it.
func (r *Resolver) InferenceTimeout() time.Duration { return r.bounds.Timeout }

// ValidatePrompt rejects an empty or oversized request before any provider is built or
// any external call is made. The combined system+prompt byte length is bounded by the
// configured MaxPromptBytes (fail-closed: a non-positive config would reject nothing,
// but Validate guarantees it positive).
func (r *Resolver) ValidatePrompt(system, prompt string) error {
	if strings.TrimSpace(prompt) == "" {
		return fmt.Errorf("inference prompt is required")
	}
	if n := len(system) + len(prompt); n > r.bounds.MaxPromptBytes {
		return fmt.Errorf("inference prompt exceeds the maximum size (%d > %d bytes)", n, r.bounds.MaxPromptBytes)
	}
	return nil
}

// ResolveForFunction resolves the model a tenant's inference request should use for one
// FUNCTION — the model it assigned to that function, or its tier's marked default if it
// assigned none, in either case only if ADR-065 entitles it to that model — enforcing
// the external-routing consent gate and the per-tenant rate ceiling. This is the
// production NL-authoring path (Slice 1). Every step fails closed:
//
//  1. a tenant must be present (the caller reads it from the service-token header);
//  2. this instance must grant something to somebody (nothing granted ⇒ unavailable);
//  3. the tenant must be within its inference rate ceiling (ADR-056 §6 / ADR-023);
//  4. the tenant's facts (consent + tier) must be readable from user-management — a
//     failure is NOT permission, never a guess;
//  5. a model must resolve for the function (see model.Api.ResolveModelForFunction);
//  6. if that model routes outside the boundary (every GA kind), the tenant must have
//     opted in;
//  7. the model's API key must resolve in the same snapshot as the model.
//
// The FUNCTION IS NOT CALLER-SUPPLIED. It is decided by which resolver called this —
// inferRuleCandidate passes model.FunctionRuleDrafting. A caller able to name its own
// function would be naming its own entitlement: it would shop across functions for
// whichever one its tenant had assigned the most capable model to. The parameter exists
// so the SERVER can say which job it is doing, not so a client can.
//
// ORDERING IS LOAD-BEARING, and this preserves the property the retired active-pointer
// read used to give for free. A purely LOCAL check (does this instance grant anything
// at all?) runs before anything on the network, so an instance where AI was never
// configured short-circuits without touching user-management — the "costs nothing when
// switched off" property.
//
// The rate gate then runs BEFORE the tenant-facts read, because that read is
// deliberately UNCACHED — it queries user-management on every call so a consent
// revocation takes effect immediately — which makes it an amplifier: a caller looping
// the draft door would otherwise turn one loop into one user-management query per
// iteration. An in-memory bucket in front sheds that loop for free.
//
// Charging before the facts read means an over-rate tenant that never opted in is told
// it is rate-limited rather than that it needs consent. That ordering costs nothing:
// the consent gate still runs on every call that is under the ceiling, so no data
// crosses the boundary without it — the security invariant is unchanged, only the
// message an abusive caller sees.
//
// Consent is checked AFTER the model resolves, because which boundary question applies
// depends on which model answered: an in-boundary model needs no consent, and once the
// embedded model ships (ADR-056 §4) a tenant that consents to nothing still gets
// in-boundary drafting. Reading consent earlier would be free (it arrives on the same
// query) but applying it earlier would collapse the two axes ADR-056 decision 4 keeps
// apart.
func (r *Resolver) ResolveForFunction(ctx context.Context, tenant, function string) (*Resolved, error) {
	if strings.TrimSpace(tenant) == "" {
		return nil, fmt.Errorf("%w: no tenant in context", ErrUnavailable)
	}
	granted, err := r.api.AnyGrants(ctx)
	if err != nil {
		// Wrapped, not returned raw: this is a LOCAL store failure, and an unwrapped error
		// classifies as a provider fault — pointing an operator at their inference provider
		// when their own database is the thing that blipped. The detail is coarsened away
		// from the caller by tenantSafeError and logged server-side either way.
		return nil, fmt.Errorf("%w: could not read the provider grants: %v", ErrUnavailable, err)
	}
	if !granted {
		return nil, fmt.Errorf("%w: %w: no provider is granted to any tier or tenant", ErrUnavailable, ErrNoModel)
	}
	// Charged once per resolution, and only past the cheap local gate above, so a call
	// that could never have been served does not burn the tenant's budget.
	if r.rate != nil && !r.rate.Allow(tenant) {
		return nil, ErrRateLimited
	}
	facts, err := r.facts.Facts(ctx, tenant)
	if err != nil {
		return nil, fmt.Errorf("%w: could not read the tenant's AI settings: %v", ErrUnavailable, err)
	}
	resolved, err := r.resolve(ctx, func(ctx context.Context, _ *gorm.DB) (*model.AIProvider, error) {
		return r.chooseModel(ctx, facts, function)
	})
	if err != nil && !errors.Is(err, ErrUnavailable) && !errors.Is(err, ErrConsentRequired) {
		// Includes failure to open or finish the local read snapshot.
		return nil, fmt.Errorf("%w: could not resolve the tenant's model for %q: %v",
			ErrUnavailable, function, err)
	}
	return resolved, err
}

func (r *Resolver) chooseModel(ctx context.Context, facts TenantFacts, function string) (*model.AIProvider, error) {
	chosen, err := r.api.ResolveModelForFunction(ctx, facts.TierToken, function)
	if err != nil {
		return nil, err
	}
	if chosen == nil {
		// The caller gets one coarse answer either way (ErrUnavailable — an operator
		// resolves this, not the tenant), but the SERVER log has to name the right thing
		// to go look at, and this message used to blame the TIER unconditionally. It can
		// just as easily be the tenant's own grants or its own assignment: an
		// exception-only tenant on a tier that sells no AI has a menu the tier had no
		// part in. Sending an operator to re-package `bronze` when the row they need is
		// on the tenant is a slow way to find nothing.
		//
		// So the message enumerates every cause rather than guessing between them —
		// including the one an operator will hit most: the tier grants models but marked
		// no default, so a tenant that assigned nothing resolves to nothing. That is a
		// legitimate package rather than a fault, and the server will not fill it in.
		//
		// It deliberately does NOT branch on how many models the tenant is entitled to:
		// distinguishing "entitled to nothing" from "entitled but nothing resolved" would
		// mean re-reading the menu and asking for its SIZE, on the one code path whose
		// entire contract is that no set's size is ever consulted. A slightly longer
		// message is a better trade than a len() call living next to this decision — that
		// is exactly the shape five bugs grew out of, and the next reader should find
		// nothing here to copy.
		return nil, fmt.Errorf(
			"%w: %w: no model resolved for %q — either no model is granted to this tenant or to its tier %q, "+
				"or its tier marked no default model, or the model it assigned (or the tier default it "+
				"would fall back to) is not granted to it or is disabled",
			ErrUnavailable, ErrNoModel, function, facts.TierToken)
	}
	if model.IsExternalProviderKind(chosen.Kind) && !facts.ExternalEnabled {
		return nil, ErrConsentRequired
	}
	return chosen, nil
}

// ResolveProvider resolves a SPECIFIC provider by token for an operator smoke test
// (the ai:admin test-infer affordance). It deliberately does NOT apply the
// tenant-consent gate: the operator supplies their own test prompt against
// operator-owned instance config, so no tenant data crosses the boundary. A disabled
// provider is allowed — the operator validates the key BEFORE promoting the provider.
// The key must still resolve, so a test never calls out unauthenticated.
func (r *Resolver) ResolveProvider(ctx context.Context, token string) (*Resolved, error) {
	return r.resolve(ctx, func(_ context.Context, tx *gorm.DB) (*model.AIProvider, error) {
		matches, err := model.FindAIProvidersByToken(tx, []string{token})
		if err != nil {
			return nil, err
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("%w: no provider with that token", ErrUnavailable)
		}
		return matches[0], nil
	})
}

// An edit replaces the destination and the sealed key under the same provider ID.
// Keep selection and the local secret read in one snapshot. Tenant facts have
// already been fetched, and the caller cannot send a request until it closes.
func (r *Resolver) resolve(ctx context.Context, choose func(context.Context, *gorm.DB) (*model.AIProvider, error)) (*Resolved, error) {
	var p *model.AIProvider
	var key []byte
	err := r.api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		var err error
		p, err = choose(ctx, tx)
		if err != nil {
			return err
		}
		store, err := secrets.BindTx(r.api.Secrets, tx)
		if err == nil {
			key, err = store.Resolve(ctx, model.AIProviderSecretRef(p.ID))
		}
		if err != nil && !errors.Is(err, secrets.ErrSecretNotFound) {
			return fmt.Errorf("%w: could not resolve the provider key: %v", ErrUnavailable, err)
		}
		if len(key) == 0 {
			return fmt.Errorf("%w: %w: the provider has no API key configured", ErrUnavailable, ErrMisconfigured)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.build(p, string(key))
}

func (r *Resolver) build(p *model.AIProvider, key string) (*Resolved, error) {
	switch model.AIProviderKind(p.Kind) {
	case model.AIProviderKindAnthropic:
		provider, err := newClaudeProvider(r.client, p.Endpoint.String, p.ModelID, key, r.bounds.MaxOutputTokens)
		if err != nil {
			return nil, err
		}
		return &Resolved{Provider: provider, Token: p.Token, Kind: p.Kind}, nil
	case model.AIProviderKindOpenAICompatible:
		// The endpoint is REQUIRED here, unlike above: this kind has no built-in base URL,
		// and the constructor refuses an empty one rather than sending a real credential
		// and a tenant's prompt to whatever a bare path resolves to. Everything else on
		// this path — key resolution, the bounds, the consent gate that already ran — is
		// identical, which is the point of the interface.
		provider, err := newOpenAICompatibleProvider(r.client, p.Endpoint.String, p.ModelID, key, r.bounds.MaxOutputTokens)
		if err != nil {
			return nil, err
		}
		return &Resolved{Provider: provider, Token: p.Token, Kind: p.Kind}, nil
	default:
		return nil, fmt.Errorf("%w: %w: no implementation for provider kind %q", ErrUnavailable, ErrMisconfigured, p.Kind)
	}
}
