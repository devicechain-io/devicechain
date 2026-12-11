// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-ai-inference/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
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
func runInference(ctx context.Context, res *inference.Resolver, metrics *Metrics, resolved *inference.Resolved, req InferenceRequestInput) (*InferenceResultResolver, error) {
	inferCtx, cancel := context.WithTimeout(ctx, res.InferenceTimeout())
	defer cancel()
	out, err := resolved.Provider.Infer(inferCtx, inference.Input{
		System: req.systemPrompt(),
		Prompt: req.Prompt,
	})
	if err != nil {
		// Classified by which deadline fired, not by the error's shape: only THIS
		// deadline expiring, with the caller's own context still live, is the provider
		// running out of time. A caller that went away is not a slow model.
		if errors.Is(inferCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, fmt.Errorf("%w (after %v): %v", inference.ErrTimedOut, res.InferenceTimeout(), err)
		}
		return nil, err
	}
	// Counted for BOTH entrypoints: an operator smoke test spends the same real budget
	// a tenant draft does, so excluding it would understate what the key actually cost.
	metrics.recordUsage(out.InputTokens, out.OutputTokens)
	return &InferenceResultResolver{candidate: out.Candidate, model: out.Model, provider: resolved.Token}, nil
}

// tenantSafeError coarsens an inference error for the TENANT-facing path. Two
// sentinels are surfaced as-is because each is actionable by the caller and neither
// reveals anything but the caller's own situation: ErrConsentRequired (the tenant opts
// in) and ErrRateLimited (the caller retries shortly). Everything else collapses to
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
		log.Info().Err(err).Msg("inferRuleCandidate inference timed out")
		return inference.ErrTimedOut
	}
	log.Warn().Err(err).Msg("inferRuleCandidate inference failed")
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
// This is the WHOLE tenant-facing surface of the service. ai:infer is a tenant-tier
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
	if r.Inference == nil {
		return nil, fmt.Errorf("inference is not configured")
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, fmt.Errorf("inference requires a tenant context")
	}
	if err := r.Inference.ValidatePrompt(args.Request.systemPrompt(), args.Request.Prompt); err != nil {
		return nil, err
	}
	// Every exit past this point records exactly one outcome, so the served + shed +
	// denied counts reconcile against the requests that reached the cascade.
	// The function is decided HERE, by which resolver this is — never read from the
	// request. inferRuleCandidate drafts detection rules, so it asks for the model the
	// tenant assigned to rule-drafting. A caller-supplied function token would be a
	// client-settable entitlement surface: it would let a caller shop across functions
	// for whichever one its tenant pointed at the most capable model.
	resolved, err := r.Inference.ResolveForFunction(ctx, tenant, model.FunctionRuleDrafting)
	if err != nil {
		r.Metrics.recordCall(outcomeFor(err))
		return nil, tenantSafeError(err)
	}
	// The usage receipt is best effort: a failed write is counted and logged, and the call
	// goes ahead exactly as it would have without it (recordInferenceReceipt).
	recordInferenceReceipt(ctx, r.Metrics)
	result, err := runInference(ctx, r.Inference, r.Metrics, resolved, args.Request)
	if err != nil {
		r.Metrics.recordCall(outcomeFor(err))
		return nil, tenantSafeError(err)
	}
	r.Metrics.recordCall(outcomeServed)
	return result, nil
}

// receiptWriteTimeout bounds the receipt write. A provider call takes seconds; the write is
// one indexed insert, so this only matters when the database is hung, and then it caps the
// delay the receipt can add to the call rather than letting it wait on the request deadline.
const receiptWriteTimeout = 500 * time.Millisecond

// recordInferenceReceipt commits one usage receipt for a tenant inference that resolved a
// provider and is about to call it. It is BEST EFFORT and never fails the call: a receipt store
// that is missing, slow, down or behind the erasure fence leaves the inference exactly as it was
// before receipts existed, and the loss is counted on ai_inference_usage_receipts_lost_total by
// reason. Metering must not be able to take the feature down. The cost on the call path is one
// insert (measured well under a millisecond), against a provider call of seconds, which is why
// this one is written inline rather than batched like the connector receipts.
func recordInferenceReceipt(ctx context.Context, metrics *Metrics) {
	api, _ := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	if api == nil || api.RDB == nil {
		metrics.recordReceiptLost(receiptLostWriteFailed)
		log.Warn().Msg("Inference usage receipt store is unavailable; the call proceeds and the receipt is counted as lost.")
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), receiptWriteTimeout)
	defer cancel()
	err := api.RecordInferenceReceipt(writeCtx)
	switch {
	case err == nil:
	case errors.Is(err, rdb.ErrTenantPurged):
		metrics.recordReceiptLost(receiptLostTenantPurged)
	default:
		metrics.recordReceiptLost(receiptLostWriteFailed)
		log.Warn().Err(err).Msg("Could not write an inference usage receipt; the call proceeds and the receipt is counted as lost.")
	}
}
