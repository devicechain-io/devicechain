// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/devicechain-io/dc-ai-inference/config"
	"github.com/devicechain-io/dc-ai-inference/consoleread"
	"github.com/devicechain-io/dc-ai-inference/graphql"
	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-ai-inference/model"
	"github.com/devicechain-io/dc-ai-inference/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/governance"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

var (
	Microservice  *core.Microservice
	Configuration *config.AiInferenceConfiguration

	// Svc owns the managers below and the order of all four of their lifecycle phases.
	Svc *service.Service

	RdbManager *rdb.RdbManager

	SecretStore       secrets.SecretStore
	Api               *model.Api
	InferenceResolver *inference.Resolver
	AssistantResolver *inference.Resolver // nil unless the Preview is on
	// AssistantPrune deletes old assistant records and daily counts. It runs with the Preview off too.
	AssistantPrune *core.PeriodicTask
	// Receipts is the process's best-effort usage-receipt batcher and ReceiptStore what it
	// writes through: the receipt pools, never the live pool (usagereceipt.Pools).
	Receipts     *usagereceipt.Batcher
	ReceiptStore *model.InferenceReceipts
)

func main() {
	callbacks := core.LifecycleCallbacks{
		Initializer: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: afterMicroserviceInitialized,
		},
		Starter: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: afterMicroserviceStarted,
		},
		Stopper: core.LifecycleCallback{
			Preprocess:  beforeMicroserviceStopped,
			Postprocess: func(ctx context.Context) error { return Svc.StopRefreshes(ctx) },
		},
		Terminator: core.LifecycleCallback{
			Preprocess:  beforeMicroserviceTerminated,
			Postprocess: func(context.Context) error { return nil },
		},
	}
	Microservice = core.NewMicroservice(callbacks)
	Microservice.Run()
}

// parseConfiguration parses the typed configuration from raw bytes (unknown keys rejected).
func parseConfiguration() error {
	cfg := &config.AiInferenceConfiguration{}
	if err := core.LoadConfiguration(Microservice.MicroserviceConfigurationRaw, cfg); err != nil {
		return err
	}
	Configuration = cfg
	return nil
}

// buildInferenceResolver constructs the fail-closed inference resolver over the
// provider store, the configured per-call bounds, and the tenant-facts reader. That
// reader answers both per-call questions from ONE user-management tenantGovernance
// query over a service token (least-privilege tenant:read, mirroring the egress-limit
// fetcher): the ai_external_enabled consent flag (ADR-056 §6) and the tenant's tier
// (ADR-065), which is what the model menu resolves against. When the shared service
// secret or the user-management endpoint is absent, a DENY-ALL reader is injected so
// the NL-authoring path is cleanly unavailable rather than silently permissive (the
// ai:admin operator smoke test resolves a named provider and reads no tenant facts, so
// it still works).
func buildInferenceResolver() *inference.Resolver {
	bounds := inference.Bounds{
		MaxOutputTokens: Configuration.MaxOutputTokens,
		MaxPromptBytes:  Configuration.MaxPromptBytes,
		Timeout:         time.Duration(Configuration.InferenceTimeoutMs) * time.Millisecond,
	}

	// The platform per-tenant ceiling every tenant is metered at absent an override.
	// Declared per minute; converted once, here, through the dimension that owns the
	// unit, so it cannot disagree with a fetched override (which converts the same way).
	def := governance.Limits{
		RatePerSecond: governance.AIInference.PerSecond(Configuration.InferenceRequestsPerMinute),
		Burst:         Configuration.InferenceBurst,
	}

	infra := Microservice.InstanceConfiguration.Infrastructure
	peers := svcclient.NewPeers(infra, Microservice.FunctionalArea)
	var facts inference.TenantFactsReader
	var client *svcclient.Client
	seam, peerErr := peers.UserManagement(auth.TenantRead)
	if peerErr != nil {
		log.Warn().Msg("Service secret or user-management endpoint not configured — a tenant's external-routing consent and tier cannot be read; the NL-authoring inference path is unavailable (fail-closed, ADR-056/065). The ai:admin provider smoke test is unaffected.")
		facts = inference.NewDeniedTenantFactsReader("service-to-service auth is not configured")
	} else {
		// One service-token client backs both reads: the tenant facts (consent + tier)
		// and the rate overrides come from the same tenantGovernance query under the same
		// least-privilege tenant:read.
		client = seam.Client
		umURL := seam.URL
		facts = inference.NewServiceTenantFactsReader(client, umURL)
		log.Info().Str("userManagement", umURL).
			Float64("requestsPerMinute", Configuration.InferenceRequestsPerMinute).
			Int("burst", Configuration.InferenceBurst).
			Msg("External-routing consent, tenant tier + per-tenant inference rate read from user-management tenantGovernance (fail-closed, ADR-056/065).")
	}

	rate := buildRateLimiter(def, infra, client, governance.NewUnresolvedAdmissions(Microservice, governance.AIInference), RdbManager.Database)
	return inference.NewResolver(Api, facts, rate, bounds, nil)
}

// buildAssistantResolver is the drafting resolver over the Console assistant's guarded
// connection, or nil when the instance has not opted in to the Preview.
func buildAssistantResolver(drafts *inference.Resolver) (*inference.Resolver, error) {
	enabled, err := config.AssistantPreview(os.Getenv)
	if err != nil || !enabled {
		return nil, err
	}
	allow, err := egress.ParsePrefixes(Configuration.AssistantAllowedDestinations)
	if err != nil {
		return nil, err
	}
	return drafts.WithAssistantClient(inference.NewAssistantClient(egress.NewGuard(allow)))
}

// buildRateLimiter is the per-tenant inference rate gate. With client nil (no service auth
// or user-management configured) every tenant is metered at the platform default — the gate
// is still wired, since the default is itself a limit. Otherwise per-tenant overrides are read
// from user-management's tenantGovernance, failing open to the default. unresolved counts the
// admissions made at the default for want of a tenant's own ceiling. A tenant here comes from
// an authenticated caller's token, so it always gets an allowance of its own.
// Admission state is shared through the service database, failing closed on store errors.
func buildRateLimiter(def governance.Limits, infra mscfg.InfrastructureConfiguration, client *svcclient.Client,
	unresolved func(core.CeilingSource), db *gorm.DB) inference.RateGate {
	if client == nil {
		return &sharedInferenceLimiter{db: db, resolve: core.StaticCeiling(def.RatePerSecond, def.Burst), unresolved: unresolved}
	}
	umURL := infra.UserManagement.Endpoint().GraphQLURL()
	resolver := governance.NewServiceLimitResolver(client, umURL, def, governance.AIInference)
	return &sharedInferenceLimiter{db: db, resolve: resolver.Ceiling, unresolved: unresolved}
}

// afterMicroserviceInitialized initializes components after the microservice is up.
// The service is synchronous (no NATS): it persists the provider list and, from slice
// 0c, serves inference requests over GraphQL. core/service builds the relational and
// GraphQL managers and owns the order of all four lifecycle phases.
func afterMicroserviceInitialized(ctx context.Context) error {
	if err := parseConfiguration(); err != nil {
		return err
	}

	var providers map[gqlcore.ContextKey]interface{}
	var metrics *graphql.Metrics

	Svc = service.New(Microservice, service.Spec{
		GovernanceRefreshes: true,
		// The rdb manager runs the secret-store + provider migrations under the startup
		// advisory lock. It is initialized before the secret store, which reads from the
		// same database.
		Rdb: &service.RdbSpec{
			AppendOnly: []any{&model.InferenceUsageReceipt{}}, // and the audit journal
			Migrations: schema.Migrations,
			Instance:   Microservice.InstanceConfiguration.Persistence.Rdb,
			Config:     Configuration.RdbConfiguration,
		},
		AfterRdb: func(ctx context.Context, m *service.Managers) error {
			RdbManager = m.Rdb

			// Build the envelope-encrypted secret store (ADR-059) over the service DB: each
			// provider API key lives here, resolved server-internal at inference time. Fails
			// startup closed on an unbuilt backend/provider or a missing instance root key.
			store, err := secrets.NewFromConfig(ctx, Microservice.InstanceConfiguration.Infrastructure.Secrets, RdbManager.Database)
			if err != nil {
				return err
			}
			SecretStore = store

			// Build the provider store and inject it as a GraphQL provider so the resolvers
			// resolve it (and its secret store, for hasSecret) from the request context.
			Api = model.NewApi(RdbManager, SecretStore)

			// Build the fail-closed inference resolver: the menu resolution + the
			// external-routing consent gate + key resolution + provider construction. It is
			// the ONE place external routing is authorized (ADR-056). The root resolver holds it.
			InferenceResolver = buildInferenceResolver()
			if AssistantResolver, err = buildAssistantResolver(InferenceResolver); err != nil {
				return err
			}

			providers = map[gqlcore.ContextKey]interface{}{
				gqlcore.ContextRdbKey: RdbManager,
				gqlcore.ContextApiKey: Api,
			}
			// One Metrics instance across both planes: an operator smoke test and a tenant
			// draft spend the same key against the same budget, so they must count into the
			// same series (see runInference).
			metrics = graphql.NewMetrics(Microservice)

			// Usage receipts, best effort and off the request path, written through pools of
			// their own (usagereceipt). Built once per process; drained and closed on stop.
			ReceiptStore = model.NewInferenceReceipts(RdbManager)
			Receipts = usagereceipt.NewMeteredBatcher(ReceiptStore, Microservice,
				"ai_inference_usage_receipts_lost_by_tenant_total", "inference", metrics.RecordReceiptsLost)

			AssistantPrune = core.NewPeriodicTask(Microservice.FunctionalArea, "assistant-record-prune", time.Hour, Api.PruneAssistantTurns,
				core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("assistant_record_prune"))
			if err := AssistantPrune.Initialize(context.Background()); err != nil {
				return err
			}

			Microservice.StartInstanceAuthGate(ctx)
			return nil
		},
		GraphQL: &service.GraphQLSpec{
			Schema: graphql.SchemaContent,
			Resolver: func() interface{} {
				return &graphql.SchemaResolver{
					Area:      string(Microservice.FunctionalArea),
					Inference: InferenceResolver,
					Assistant: AssistantResolver,
					Reads:     consoleread.New(),
					Metrics:   metrics,
					Receipts:  Receipts,
				}
			},
			Providers:   func() map[gqlcore.ContextKey]interface{} { return providers },
			ExecTimeout: graphQLExecTimeout(),
		},
	})
	if err := Svc.Initialize(ctx); err != nil {
		return err
	}

	// The instance-scoped provider admin API (ADR-056 §4, re-homed by ADR-065),
	// served on the shared http server at /admin/graphql. It validates identity-tier
	// tokens rather than tenant access tokens and runs in the system context — the
	// same lane user-management's admin API uses (ADR-033).
	//
	// This endpoint IS the fix: the provider list is instance config an operator
	// owns, but it used to be served on the tenant data plane, so the only way to
	// reach it was from inside a tenant. Registered here, before the GraphQL server
	// starts in afterMicroserviceStarted.
	registerAdminHandler(providers, metrics)
	return nil
}

// registerAdminHandler parses the admin schema and registers its identity-token
// handler on the default mux. It shares the data plane's context providers (the
// same Api over the same RdbManager + secret store) — the planes differ in who may
// call them, not in what they read.
func registerAdminHandler(providers map[gqlcore.ContextKey]interface{}, metrics *graphql.Metrics) {
	adminSchema := gqlcore.MustParseSchema(graphql.AdminSchemaContent, &graphql.AdminResolver{
		Inference: InferenceResolver,
		Metrics:   metrics,
	})
	admin := gqlcore.NewAdminHttpHandler(adminSchema, providers, Microservice.Readiness)
	admin.ExecTimeout = graphQLExecTimeout()
	Microservice.Mux().Handle("/admin/graphql", admin)
}

// graphQLExecTimeout is this service's request execution deadline. One request makes at
// most one provider call (the compile/repair loop that can make several runs in the
// caller, event-processing, one request per attempt), so the deadline is the configured
// per-call timeout plus a margin for the rest of the request. The platform default
// would end a call that is still legitimately waiting on its provider; this is still a
// bound, just one that sits above the inference ceiling.
func graphQLExecTimeout() time.Duration {
	perCallMs := config.MaxInferenceTimeoutMs // the ceiling, when no configuration is loaded
	if Configuration != nil {
		perCallMs = Configuration.InferenceTimeoutMs
	}
	return time.Duration(perCallMs)*time.Millisecond + 30*time.Second
}

// afterMicroserviceStarted starts components after the microservice is started.
func afterMicroserviceStarted(ctx context.Context) error {
	if err := Svc.Start(ctx); err != nil {
		return err
	}
	return AssistantPrune.Start(ctx)
}

// receiptDrainTimeout bounds how long a stop waits to write the usage receipts still pending.
const receiptDrainTimeout = 10 * time.Second

// beforeMicroserviceStopped stops components in reverse dependency order.
func beforeMicroserviceStopped(ctx context.Context) error {
	var pruneErr error
	if AssistantPrune != nil { // nil when initialization did not get that far
		pruneErr = AssistantPrune.Stop(ctx)
	}
	err := errors.Join(pruneErr, Svc.Stop(ctx))
	// The GraphQL server has stopped admitting calls, so drain the receipts they admitted,
	// bounded so a stalled database cannot hold the stop.
	drain, cancel := context.WithTimeout(ctx, receiptDrainTimeout)
	Receipts.Flush(drain)
	cancel()
	if closeErr := ReceiptStore.Close(); closeErr != nil {
		log.Warn().Err(closeErr).Msg("Could not close the usage receipt pools.")
	}
	return err
}

// beforeMicroserviceTerminated terminates components in reverse dependency order.
func beforeMicroserviceTerminated(ctx context.Context) error {
	return Svc.Terminate(ctx)
}
