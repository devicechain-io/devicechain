// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-ai-inference/model"
	"github.com/devicechain-io/dc-microservice/aiwire"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
)

// InferenceRequestInput is the inbound inference request (a prompt + optional system
// prompt). The output-token cap, endpoint, and timeout are server-side (config +
// provider row), never caller-supplied.
type InferenceRequestInput struct {
	Prompt string
	System *string
}

// systemPrompt returns the optional system prompt ("" when absent).
func (in InferenceRequestInput) systemPrompt() string {
	if in.System == nil {
		return ""
	}
	return *in.System
}

// runInference validates the prompt, applies the configured per-call deadline, runs
// the provider, and shapes the result. Shared by both inference entrypoints — the
// tenant path here and the operator smoke test on the admin plane — which is why it
// is a free function taking what it needs rather than a method on either resolver
// root. The caller has already resolved the provider through the fail-closed
// cascade.
func runInference(ctx context.Context, res *inference.Resolver, metrics *Metrics, resolved *inference.Resolved, req InferenceRequestInput, maxOutputTokens int) (*InferenceResultResolver, error) {
	inferCtx, cancel := context.WithTimeout(ctx, res.InferenceTimeout())
	defer cancel()
	out, err := resolved.Provider.Infer(inferCtx, inference.Input{
		System:          req.systemPrompt(),
		Prompt:          req.Prompt,
		MaxOutputTokens: maxOutputTokens,
	})
	// Counted for BOTH entrypoints: an operator smoke test spends the same real budget
	// a tenant draft does, so excluding it would understate what the key actually cost.
	// Before the error: an answer that was cut off or declined was paid for too.
	metrics.recordUsage(out.InputTokens, out.OutputTokens)
	if err != nil {
		// Classified by which deadline fired, not by the error's shape: only THIS
		// deadline expiring, with the caller's own context still live, is the provider
		// running out of time. A caller that went away is not a slow model.
		if errors.Is(inferCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, fmt.Errorf("%w (after %v): %v", inference.ErrTimedOut, res.InferenceTimeout(), err)
		}
		return nil, err
	}
	return &InferenceResultResolver{candidate: out.Candidate, model: out.Model, provider: resolved.Token}, nil
}

// tenantSafeError coarsens an inference error for the TENANT-facing path. A sentinel is
// surfaced as-is when what the caller should do next depends on it and it reveals nothing
// about the provider, its endpoint or its key. Everything else collapses to
// the bare ErrUnavailable sentinel with the detail logged server-side, so an
// unprivileged caller never learns internal topology (the user-management URL, the
// provider endpoint) or which specific gate tripped. The operator testAiProvider path
// keeps the detailed error (same trust tier as the config).
//
// Rate-limiting is NOT logged at Warn: a rising rate-limited count is the operator's
// signal (see the shed metric), and a per-call warn would flood the log for exactly
// the sustained-over-quota caller it fires on — the ADR-023 G.1 lesson.
// Each branch returns the BARE sentinel rather than err, so the coarsening is
// structural: a future producer that wraps a sentinel with detail (a tenant id, an
// upstream message) cannot leak that wrapping through this seam by accident. Today's
// producers return bare sentinels, so this changes nothing observable.
func tenantSafeError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, inference.ErrConsentRequired):
		return inference.ErrConsentRequired
	case errors.Is(err, inference.ErrRateLimited):
		return inference.ErrRateLimited
	case errors.Is(err, inference.ErrTimedOut):
		// Actionable by the caller (retry) and topology-free; the detail — which
		// provider, how long — stays in the server log.
		log.Info().Err(err).Msg("Tenant inference timed out")
		return inference.ErrTimedOut
	}
	for _, cause := range []error{inference.ErrNoModel, inference.ErrMisconfigured, inference.ErrCutOff, inference.ErrRefused} {
		if errors.Is(err, cause) {
			log.Warn().Err(err).Msg("Tenant inference failed")
			return cause
		}
	}
	log.Warn().Err(err).Msg("Tenant inference failed")
	return inference.ErrUnavailable
}

// InferRuleCandidate runs a prompt through the tenant's DEFAULT model on behalf of a tenant's
// NL-authoring request (ADR-056 Zone 1). Gated by the least-privilege ai:infer
// authority (the event-processing service token holds it, Slice 1); the tenant comes
// from context (the service-token X-DC-Tenant header). The resolver enforces the
// external-routing consent gate fail-closed — this resolver never reaches a provider
// without it. The returned candidate is validated downstream by rules.Compile; it is
// not trusted or persisted here.
//
// Together with InferSolutionCandidate this is the WHOLE tenant-facing surface of the service. ai:infer is a tenant-tier
// authority and is deliberately far narrower than ai:admin: a holder can run a
// prompt through the model its tier offers; it cannot read, list, or change the provider
// config (that is ai:admin, system-tier, on the admin plane).
//
// Its usual caller is event-processing's service token, but it is NOT restricted to one:
// tenant-tier means a tenant access token carrying ai:infer (or "*") reaches this
// resolver directly over the published ingress, prompt and system prompt of its
// choosing. Everything that bounds the cost and the blast radius is a gate below —
// consent, the tier menu, the rate ceiling, the size caps — not the authority. Do not
// add a control here that assumes a service token on the other end. See auth.AIInfer.
func (r *SchemaResolver) InferRuleCandidate(ctx context.Context, args struct {
	Request InferenceRequestInput
}) (*InferenceResultResolver, error) {
	if err := auth.Authorize(ctx, auth.AIInfer); err != nil {
		return nil, err
	}
	return r.infer(ctx, model.FunctionRuleDrafting, args.Request, 0)
}

// solutionCaller is the one service that may ask for a solution draft: it owns the recipe's checks.
const solutionCaller = "event-processing"

// InferSolutionCandidate runs a solution-drafting prompt through the tenant's model for that
// function. Unlike the rule door it is restricted to event-processing's own login, so its size
// limits and its attempt budget cannot be walked around by calling it directly.
func (r *SchemaResolver) InferSolutionCandidate(ctx context.Context, args struct {
	Request InferenceRequestInput
}) (*InferenceResultResolver, error) {
	if err := auth.AuthorizeService(ctx, auth.AIInfer); err != nil {
		return nil, auth.ErrForbidden
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims.Subject != solutionCaller || auth.IsAgentOrigin(claims) {
		return nil, auth.ErrForbidden
	}
	if n := len(args.Request.systemPrompt()) + len(args.Request.Prompt); n > aiwire.SolutionPromptBytes {
		return nil, fmt.Errorf("solution prompt exceeds the maximum size (%d > %d bytes)", n, aiwire.SolutionPromptBytes)
	}
	return r.infer(ctx, model.FunctionSolutionDrafting, args.Request, aiwire.SolutionOutputTokens)
}

// infer is one authorized call for one function: the gates, the usage receipt, the provider and
// exactly one recorded outcome.
//
// function is decided by WHICH RESOLVER calls this, never read from the request: a caller-supplied
// function token would be a client-settable entitlement surface, letting a caller shop across
// functions for whichever one its tenant pointed at the most capable model.
func (r *SchemaResolver) infer(ctx context.Context, function string, req InferenceRequestInput, maxOutputTokens int) (*InferenceResultResolver, error) {
	return r.inferWith(ctx, r.Inference, function, req, maxOutputTokens, nil)
}

// inferWith is infer over a named resolver: the assistant's carries its own provider connection.
// admit, when given, is asked last, after every gate and before the provider, so a call that no
// gate would let through costs nothing. Its error is served as it is.
func (r *SchemaResolver) inferWith(ctx context.Context, res *inference.Resolver, function string, req InferenceRequestInput, maxOutputTokens int, admit func(context.Context) error) (*InferenceResultResolver, error) {
	if res == nil {
		return nil, fmt.Errorf("inference is not configured")
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, fmt.Errorf("inference requires a tenant context")
	}
	if err := res.ValidatePrompt(req.systemPrompt(), req.Prompt); err != nil {
		return nil, err
	}
	// Every exit past this point records exactly one outcome, so the served + shed +
	// denied counts reconcile against the requests that reached the cascade.
	resolved, err := res.ResolveForFunction(ctx, tenant, function)
	if err != nil {
		r.Metrics.recordCall(outcomeFor(err))
		return nil, tenantSafeError(err)
	}
	if admit != nil {
		if err := admit(ctx); err != nil {
			r.Metrics.recordCall(outcomeFor(err))
			return nil, err
		}
	}
	// The usage receipt: an in-memory admission, written later off this path and counted as
	// lost if it cannot be (usagereceipt.Batcher). It can never delay or fail the call.
	r.Receipts.Admit(tenant, rand.Text())
	result, err := runInference(ctx, res, r.Metrics, resolved, req, maxOutputTokens)
	if err != nil {
		r.Metrics.recordCall(outcomeFor(err))
		return nil, tenantSafeError(err)
	}
	r.Metrics.recordCall(outcomeServed)
	return result, nil
}
