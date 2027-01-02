// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	_ "embed"
	"github.com/devicechain-io/dc-microservice/usagereceipt"

	"github.com/devicechain-io/dc-ai-inference/consoleread"
	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-ai-inference/model"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
)

//go:embed schema.graphql
var SchemaContent string

// SchemaResolver is the root resolver for the ai-inference DATA plane: the service
// identity and the fail-closed inference call made on a tenant's behalf. The
// operator-facing provider CRUD lives on AdminResolver, a separate root served at
// /admin/graphql behind an identity token (ADR-065) — a tenant does not administer
// instance config.
type SchemaResolver struct {
	// Area is the deployed functional area, returned by aiInferenceInfo.
	Area string
	// Inference resolves and runs a provider call, fail-closed. Built once at startup
	// (a stateless singleton, like Area) and shared across requests; the inference
	// mutations dispatch through it. Nil disables the inference mutations (they return
	// an error), so a partial deployment cannot serve an unwired inference path.
	Inference *inference.Resolver
	// Assistant is Inference over the Console assistant's own guarded connection. Nil when the
	// instance has not opted in to the Preview, and then no assistant question reaches a provider.
	Assistant *inference.Resolver
	// Reads makes the assistant's reads as the person asking.
	Reads *consoleread.Reader
	// Metrics counts inference outcomes and token spend. Nil-safe: a resolver built
	// without a Microservice (unit tests) runs unmeasured.
	Metrics *Metrics
	// Receipts admits one usage receipt per tenant inference handed to a provider, best
	// effort and off the request path (usagereceipt.Batcher). Nil captures nothing.
	Receipts *usagereceipt.Batcher
}

// apiFrom returns the provider api from context (injected as a provider in main).
// It is a free function rather than a method because both resolver roots need it
// and neither owns it — the api is request context, not resolver state.
func apiFrom(ctx context.Context) *model.Api {
	return ctx.Value(gqlcore.ContextApiKey).(*model.Api)
}

// serviceInfoResolver resolves the ServiceInfo type.
type serviceInfoResolver struct {
	area string
}

// AiInferenceInfo returns the non-sensitive service identity.
func (r *SchemaResolver) AiInferenceInfo() *serviceInfoResolver {
	return &serviceInfoResolver{area: r.Area}
}

// Area resolves ServiceInfo.area.
func (r *serviceInfoResolver) Area() string { return r.area }
