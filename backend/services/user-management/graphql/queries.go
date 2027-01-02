// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"gorm.io/gorm"
)

// TenantResolver resolves the Tenant GraphQL type: the control-plane tenant the
// caller is acting within. It backs the console's tenant header and carries the
// resolved white-labeling branding (ADR-038). It holds a back-reference to the
// schema resolver so the branding field can reach the settings service (the
// cascade's default tier).
type TenantResolver struct {
	t   *iam.Tenant
	svc *SchemaResolver
}

func (r *TenantResolver) Token() string        { return r.t.Token }
func (r *TenantResolver) Name() *string        { return util.NullStr(r.t.Name) }
func (r *TenantResolver) Description() *string { return util.NullStr(r.t.Description) }

func tenantIncarnation(t *iam.Tenant) string {
	return t.CreatedAt.UTC().Format(time.RFC3339Nano)
}

func (r *TenantResolver) CreatedTime() *string {
	return new(tenantIncarnation(r.t))
}

// Tenant describes the tenant the caller is acting within (ADR-033 data plane).
// It is self-scoped — a caller only ever sees their own tenant, resolved from the
// tenant in their access token — so being authenticated to the tenant is enough.
func (r *SchemaResolver) Tenant(ctx context.Context) (*TenantResolver, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return nil, auth.ErrUnauthenticated
	}
	t, err := r.getIdentityManager(ctx).CurrentTenant(ctx, claims.Tenant)
	if err != nil {
		return nil, err
	}
	return &TenantResolver{t: t, svc: r}, nil
}

// TenantGovernanceResolver resolves the TenantGovernance type: a tenant's EFFECTIVE
// ceilings, already folded over its ADR-065 tier. A null field means neither the
// tenant nor its tier declares one, so the enforcing service applies the platform
// default — a null here is "inherit", never "unlimited".
//
// This is where the ADR-065 cascade is assembled, and it is deliberately assembled
// HERE rather than at the consumer. core/governance already folds whatever this
// returns onto the platform default, so resolving `tenant override ?? tier` at the
// authority makes the full cascade — per-tenant override → tier → platform default
// (decision 5) — fall out with NO change to any enforcing service, and without the
// tier (a user-management entity) leaking across a service boundary into every
// consumer of the query.
//
// The tier's VALUES are invisible on the wire on purpose. A service enforcing a
// ceiling has no business knowing WHY the number is what it is; that provenance
// question is the admin plane's, which exposes the tier and the tenant's override
// separately so effective settings stay inspectable as tier + delta rather than an
// opaque merged blob (decision 7).
//
// The tier's IDENTITY is a different matter, and tierToken below exposes it. That is
// not a softening of the rule above but a distinct need: ai-inference resolves which
// AI models a tenant may use from its own tier↔provider grant tables (ADR-065 decision
// 10), and this service cannot fold that for it the way it folds a ceiling, because it
// cannot see providers at all — ai-inference is an opt-in area and user-management
// ships in every profile, so it may never reference one. A ceiling is a number we can
// resolve; a menu is a set only the other service can. GraphQL field selection keeps
// the original property intact for everyone else: the services enforcing ceilings do
// not select tierToken and so never learn the provenance of their numbers.
type TenantGovernanceResolver struct {
	t *iam.Tenant
}

// rate folds one dimension's rate down the ADR-065 decision 5 cascade — the
// tenant's own override, else the tier's setting, else null (inherit the platform
// default).
//
// The fold itself lives on iam.Tenant, not here, because the admin plane resolves
// the SAME cascade to show an operator what a tenant is metered at and why. Two
// implementations would eventually disagree, and the one an operator reads would be
// the one that is wrong. This surface simply drops the provenance the admin plane
// keeps: a service enforcing a ceiling has no business knowing WHY the number is
// what it is.
func (r *TenantGovernanceResolver) rate(dim governance.Dimension) *float64 {
	v, _ := r.t.EffectiveRate(dim)
	return v
}

// burst folds one dimension's burst the same way, adapting to the GraphQL Int — and
// refusing, rather than wrapping, a value the Int cannot hold (util.IntPtrInt32).
func (r *TenantGovernanceResolver) burst(field string, dim governance.Dimension) (*int32, error) {
	v, _ := r.t.EffectiveBurst(dim)
	return util.IntPtrInt32(field, v)
}

func (r *TenantGovernanceResolver) IngestReadingsPerSecond() *float64 {
	return r.rate(governance.Ingest)
}

func (r *TenantGovernanceResolver) IngestBurst() (*int32, error) {
	return r.burst("ingestBurst", governance.Ingest)
}

func (r *TenantGovernanceResolver) OutboundCallsPerSecond() *float64 {
	return r.rate(governance.Outbound)
}

func (r *TenantGovernanceResolver) OutboundBurst() (*int32, error) {
	return r.burst("outboundBurst", governance.Outbound)
}

// AiExternalEnabled resolves the tenant's external-AI consent as a non-null
// boolean, fail-closed: a nil column (never opted in) reads as false. Unlike the
// rate overrides above — where nil means "inherit a platform default" — there is
// no default to inherit here; nil means "no consent". The ai-inference service
// reads this over a service token before it may route the tenant's data to an
// external model (ADR-056 §6).
func (r *TenantGovernanceResolver) AiExternalEnabled() bool {
	return r.t.AiExternalEnabled != nil && *r.t.AiExternalEnabled
}

// AiInferenceRequestsPerMinute / AiInferenceBurst resolve the tenant's AI-inference
// rate overrides (ADR-056 §6 / ADR-023). Unlike the consent flag above these are
// ordinary nullable ceilings: nil means "inherit the platform default", which is
// itself a real limit. Read by the ai-inference service over a service token.
func (r *TenantGovernanceResolver) AiInferenceRequestsPerMinute() *float64 {
	return r.rate(governance.AIInference)
}

func (r *TenantGovernanceResolver) AiInferenceBurst() (*int32, error) {
	return r.burst("aiInferenceBurst", governance.AIInference)
}

// ProvisioningRegistrationsPerSecond / ProvisioningBurst resolve the tenant's
// self-registration ceiling down the same cascade as every rate — override, else tier,
// else null. Null means neither declares one and the reader (device-management) applies
// its platform default, which is itself a real limit, never unlimited.
func (r *TenantGovernanceResolver) ProvisioningRegistrationsPerSecond() *float64 {
	return r.rate(governance.Provisioning)
}

func (r *TenantGovernanceResolver) ProvisioningBurst() (*int32, error) {
	return r.burst("provisioningBurst", governance.Provisioning)
}

// ShedPriority resolves the tenant's ADR-063 shed priority (1–100) down the same
// cascade the ceilings use — override, else tier, else null. Null means "no priority
// resolved from the tenant or its tier"; the reader (event-sources) substitutes the
// platform fail-safe (governance.DefaultShedPriority, a bronze-band value), never
// gold. A scalar preference, not a ceiling — the provenance is dropped here like the
// rates, since a service acting on it has no business knowing which level won.
func (r *TenantGovernanceResolver) ShedPriority() (*int32, error) {
	v, _ := r.t.EffectiveShedPriority()
	return util.IntPtrInt32("shedPriority", v)
}

// HeldCommandCeiling resolves how many commands this tenant may park in the HELD state
// down the same cascade — override, else tier, else null. Null means "no bound resolved
// from the tenant or its tier"; the reader (command-delivery) substitutes its own
// configured default, which is itself a real bound. Null is inherit, never unlimited —
// and unlike a rate ceiling, an unbounded reading here would not merely admit traffic,
// it would let a tenant's offline backlog grow in durable storage indefinitely.
//
// The provenance is dropped here like the rates: a service enforcing the bound has no
// business knowing which level won. That belongs to the admin plane.
func (r *TenantGovernanceResolver) HeldCommandCeiling() (*int32, error) {
	v, _ := r.t.EffectiveHeldCommandCeiling()
	return util.IntPtrInt32("heldCommandCeiling", v)
}

// The three geofence caps, each resolved down the same cascade — override, else tier, else
// null. Null means "no cap resolved from the tenant or its tier"; the reader
// (device-management) substitutes the platform default, which is itself a real bound. Null is
// inherit, never unlimited.
//
// 🔴 NOTHING READS THESE YET, AND THE ENFORCING READER WILL BLOCK ON THEM. device-management
// still uses its own hard constants; when it moves onto these fields it will resolve them
// SYNCHRONOUSLY, unlike every ceiling beside them. The others are read on hot paths that fail
// open to a configured default and refresh out of band; these are enforced at authoring, where a
// fail-open window produces DURABLE rows. So a slow answer here will be a slow fence mutation
// rather than a silently unbounded one — a tradeoff made on the reader's side, and worth knowing
// about on this one.
//
// The provenance is dropped here like the rates: a service enforcing a cap has no business
// knowing which level won. That belongs to the admin plane.

// GeoFencePositionCeiling resolves how many positions ONE of this tenant's fences may carry.
func (r *TenantGovernanceResolver) GeoFencePositionCeiling() (*int32, error) {
	v, _ := r.t.EffectiveGeoFencePositionCeiling()
	return util.IntPtrInt32("geoFencePositionCeiling", v)
}

// GeoFenceCeiling resolves how many fences this tenant may hold.
func (r *TenantGovernanceResolver) GeoFenceCeiling() (*int32, error) {
	v, _ := r.t.EffectiveGeoFenceCeiling()
	return util.IntPtrInt32("geoFenceCeiling", v)
}

// GeoFencePositionBudget resolves how many positions this tenant's whole fence set may carry.
func (r *TenantGovernanceResolver) GeoFencePositionBudget() (*int32, error) {
	v, _ := r.t.EffectiveGeoFencePositionBudget()
	return util.IntPtrInt32("geoFencePositionBudget", v)
}

// CalculatedMetricsPerProfile resolves how many calculated metrics one of this tenant's
// profiles may publish — the tier's setting, else null. Null means the reader
// (device-management) applies the platform default, governance's
// DefaultCalculatedMetricsPerProfile. Zero is the tier turning calculated metrics off.
func (r *TenantGovernanceResolver) CalculatedMetricsPerProfile() (*int32, error) {
	v, _ := r.t.EffectiveCalculatedMetricsPerProfile()
	return util.IntPtrInt32("calculatedMetricsPerProfile", v)
}

// IntegrationsPerTenant resolves how many inbound integrations this tenant may hold — the
// tier's setting, else null. Null means the reader (device-management) applies the platform
// default.
func (r *TenantGovernanceResolver) IntegrationsPerTenant() (*int32, error) {
	v, _ := r.t.EffectiveIntegrationsPerTenant()
	return util.IntPtrInt32("integrationsPerTenant", v)
}

func (r *TenantGovernanceResolver) fleetCeiling(key string) (*int32, error) {
	v, _, err := r.t.EffectiveFleetCeiling(key)
	if err != nil {
		return nil, err
	}
	return util.IntPtrInt32(key, v)
}

func (r *TenantGovernanceResolver) FleetTargetsPerOperation() (*int32, error) {
	return r.fleetCeiling(governance.FleetTargetsPerOperationField)
}

func (r *TenantGovernanceResolver) FleetUnpostedLines() (*int32, error) {
	return r.fleetCeiling(governance.FleetUnpostedLinesField)
}

func (r *TenantGovernanceResolver) FleetEvidenceOpenLines() (*int32, error) {
	return r.fleetCeiling(governance.FleetEvidenceOpenLinesField)
}

func (r *TenantGovernanceResolver) FleetRetainedLines() (*int32, error) {
	return r.fleetCeiling(governance.FleetRetainedLinesField)
}

func (r *TenantGovernanceResolver) FleetAttemptsPerSecond() (*int32, error) {
	return r.fleetCeiling(governance.FleetAttemptsPerSecondField)
}

// SubscriptionsPerTenant returns the tier's setting or null to inherit the instance allowance.
func (r *TenantGovernanceResolver) SubscriptionsPerTenant() (*int32, error) {
	v, _ := r.t.EffectiveSubscriptionsPerTenant()
	return util.IntPtrInt32(governance.SubscriptionsPerTenantField, v)
}

// PurgeState resolves where the tenant sits in the ADR-077 deletion lifecycle, as the
// raw state string ("active", "creation_pending", or "purging").
//
// It resolves from the tenant row itself, which is what makes it answerable at all for
// the tenant it is about: a purging tenant is still a row (that is the whole mechanism
// — the row holds the token while its data is reclaimed), and CurrentTenant reads the
// control-plane table by token without filtering the lifecycle. A design that removed
// the row at the cut would have made this query fail for exactly the tenants that need
// an answer.
//
// The state is sent rather than a boolean deliberately. The consumers gate on "not
// active", which they can compute from any state — a boolean would have to be named for
// one reading of the lifecycle and would go stale the moment a state is added between
// the cut and reclamation.
func (r *TenantGovernanceResolver) PurgeState() string {
	return string(r.t.PurgeState)
}

func (r *TenantGovernanceResolver) Incarnation() string {
	return tenantIncarnation(r.t)
}

// TierToken resolves the tenant's ADR-065 tier token — the tenant's packaging
// identity, not any value derived from it. ai-inference reads it over a service token
// and joins its own tier↔provider grants against it to resolve which AI models the
// tenant may use (decision 10); see the note on TenantGovernanceResolver for why that
// set cannot be folded here the way a ceiling is.
//
// Non-null: the tier is a NOT NULL FK on the tenant row (decision 3 — required at
// creation, which is what deletes the "what if it is unset" question rather than
// answering it), and the tenant is loaded with its tier. A defensive empty string
// rather than a nil dereference if that ever stops holding: an empty tier token
// resolves to an empty menu at the consumer, which is fail-closed — an unreadable tier
// must not fall through to somebody else's models.
func (r *TenantGovernanceResolver) TierToken() string {
	if r.t.Tier == nil {
		return ""
	}
	return r.t.Tier.Token
}

// TenantGovernance returns the governance overrides for the tenant the caller is
// acting within — the read side of ADR-023 per-tenant limits (both the ingest and
// the ADR-060 outbound dimensions), consumed by the enforcing services over a
// service token: event-sources (ingest rate), outbound-connectors (egress rate,
// sink side), and event-processing (egress rate, REACT source side). Unlike the
// self-scoped Tenant query it keys off the tenant in *context* (stamped from the
// caller's access token or, for a service token, the X-DC-Tenant header) rather
// than a claims field, so a tenant-less service token resolves the header tenant.
// Gated on tenant:read so only a caller granted that authority can read it.
func (r *SchemaResolver) TenantGovernance(ctx context.Context) (*TenantGovernanceResolver, error) {
	if err := auth.Authorize(ctx, auth.TenantRead); err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}
	t, err := r.getIdentityManager(ctx).CurrentTenant(ctx, tenant)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Said by CODE, not by message: an enforcing service reading this over a service
		// token tells "no such tenant" (a name nobody registered, say one invented on an
		// HTTP ingest path) from "could not ask" (user-management failing), and only the
		// second is an outage it must report.
		return nil, &governance.UnknownTenantError{Tenant: tenant}
	}
	if err != nil {
		return nil, err
	}
	return &TenantGovernanceResolver{t: t}, nil
}

type agentActuationStateResolver struct{ state identity.AgentActuationState }

func (r *agentActuationStateResolver) Tenant() string    { return r.state.Tenant }
func (r *agentActuationStateResolver) TenantID() *string { return r.state.TenantID }
func (r *agentActuationStateResolver) Lifecycle() string { return r.state.Lifecycle }
func (r *agentActuationStateResolver) Enabled() bool     { return r.state.Enabled }
func (r *agentActuationStateResolver) ActuationGeneration() string {
	return strconv.FormatInt(r.state.ActuationGeneration, 10)
}

// TenantAgentActuationStates reads the request tenant or an instance service's explicit batch.
func (r *SchemaResolver) TenantAgentActuationStates(ctx context.Context, args struct{ Tenants *[]string }) ([]*agentActuationStateResolver, error) {
	if err := auth.AuthorizeService(ctx, auth.TenantRead); err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}
	tenants := []string{tenant}
	if args.Tenants != nil {
		tenants = *args.Tenants
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	for _, token := range tenants {
		if claims.Tenant != "" && claims.Tenant != token {
			return nil, auth.ErrForbidden
		}
	}
	states, err := r.getIdentityManager(ctx).AgentActuationStates(ctx, tenants)
	if err != nil {
		return nil, err
	}
	out := make([]*agentActuationStateResolver, 0, len(states))
	for _, state := range states {
		out = append(out, &agentActuationStateResolver{state: state})
	}
	return out, nil
}

// TenantTokens lists every tenant token on the instance (requires the SYSTEM-tier
// tenant:read). Read by services that must act across tenants over a service token.
//
// 🔴 IT DELIBERATELY DOES NOT TAKE A TENANT FROM CONTEXT, unlike every other query on
// this plane. That is the point — the caller is asking which tenants exist, so being
// scoped to one would make the question unanswerable. What keeps it safe is the TIER
// of the authority: tenant:read is system-tier (auth.authorityTiers), so a tenant
// subject holding "*" — which means every TENANT-tier authority — does not pass it,
// and an ordinary console user cannot enumerate the instance's tenants.
func (r *SchemaResolver) TenantTokens(ctx context.Context) ([]string, error) {
	if err := auth.Authorize(ctx, auth.TenantRead); err != nil {
		return nil, err
	}
	return r.getIdentityManager(ctx).ListTenantTokens(ctx)
}

// TenantAdmissionResolver resolves the TenantAdmission GraphQL type.
type TenantAdmissionResolver struct{ tenant iam.Tenant }

func (r *TenantAdmissionResolver) Token() string { return r.tenant.Token }
func (r *TenantAdmissionResolver) CreatedAt() string {
	return tenantIncarnation(&r.tenant)
}

// TenantAdmissionPageResolver resolves the TenantAdmissionPage GraphQL type.
type TenantAdmissionPageResolver struct {
	entries []*TenantAdmissionResolver
	next    *string
}

func (r *TenantAdmissionPageResolver) Entries() []*TenantAdmissionResolver { return r.entries }
func (r *TenantAdmissionPageResolver) NextCursor() *string                 { return r.next }

// TenantAdmissions pages through every tenant with its creation time. Services only: like
// TenantTokens it names tenants other than the caller's.
func (r *SchemaResolver) TenantAdmissions(ctx context.Context, args struct{ After *string }) (*TenantAdmissionPageResolver, error) {
	if err := auth.AuthorizeService(ctx, auth.TenantRead); err != nil {
		return nil, err
	}
	var after string
	if args.After != nil {
		after = *args.After
	}
	tenants, next, err := r.getIdentityManager(ctx).TenantAdmissions(ctx, after)
	if err != nil {
		return nil, err
	}
	out := make([]*TenantAdmissionResolver, 0, len(tenants))
	for _, tenant := range tenants {
		out = append(out, &TenantAdmissionResolver{tenant: tenant})
	}
	return &TenantAdmissionPageResolver{entries: out, next: next}, nil
}

// CurrentIdentityResolver resolves the CurrentIdentity GraphQL type: the global
// identity the caller is signed in as, for display in the console (name, falling
// back to email).
type CurrentIdentityResolver struct {
	id *iam.Identity
	// scope is the caller's scope in the current tenant (ADR-081), read from the token's
	// verified claims — the scope the request is actually bounded by, not the membership's
	// stored one, which may have changed since the token was minted.
	scope auth.Scope
}

// Scope lists the anchors the signed-in member is limited to; empty for the whole tenant.
func (r *CurrentIdentityResolver) Scope() []*ScopeAnchorResolver {
	return scopeAnchors(r.scope.Anchors())
}

func (r *CurrentIdentityResolver) Email() string      { return r.id.Email }
func (r *CurrentIdentityResolver) FirstName() *string { return util.NullStrNonEmpty(r.id.FirstName) }
func (r *CurrentIdentityResolver) LastName() *string  { return util.NullStrNonEmpty(r.id.LastName) }

// Me describes the identity the caller is signed in as (ADR-033). Self-scoped:
// resolved from the email carried as the access token's subject, so being
// authenticated is enough.
func (r *SchemaResolver) Me(ctx context.Context) (*CurrentIdentityResolver, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return nil, auth.ErrUnauthenticated
	}
	id, err := r.getIdentityManager(ctx).CurrentUser(ctx, claims.Username)
	if err != nil {
		return nil, err
	}
	scope, _ := auth.ScopeFromContext(ctx)
	return &CurrentIdentityResolver{id: id, scope: scope}, nil
}

// IdentityMemberships re-reads the live memberships for a valid identity token
// (ADR-033), so the console can refresh its tenant picker after a membership
// change without a re-login. The identity token is passed as an argument and
// validated internally (like selectTenant), so this runs before a tenant is
// selected — there is no membership-bearing token to authenticate with yet.
func (r *SchemaResolver) IdentityMemberships(ctx context.Context, args struct {
	IdentityToken string
}) ([]*MembershipResolver, error) {
	infos, err := r.getIdentityManager(ctx).Memberships(ctx, args.IdentityToken)
	if err != nil {
		return nil, err
	}
	out := make([]*MembershipResolver, 0, len(infos))
	for i := range infos {
		out = append(out, &MembershipResolver{m: infos[i]})
	}
	return out, nil
}

func (r *TenantGovernanceResolver) RulesPerTenant() (*int32, error) {
	v, _ := r.t.EffectiveRulesPerTenant()
	return util.IntPtrInt32("rulesPerTenant", v)
}
