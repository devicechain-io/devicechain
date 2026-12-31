// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations against the ai-inference ADMIN plane (ADR-056 §4,
// re-homed by ADR-065). A provider is an INSTANCE-scoped, operator-managed {kind,
// endpoint, model, params, write-only API key} config. Which tenants may USE a
// provider is a separate question answered by the tier↔provider grants (ADR-065
// decision 10) — registering a model and selling it are different acts. The API key
// is write-only: it goes in on create/update (`secret`) and never comes back out —
// the read side exposes only `hasSecret`.
//
// These calls ride the IDENTITY lane (`ai-inference/admin` → /admin/graphql), like
// user-management's admin API. That is the ADR-065 correction: the provider list is
// instance config an operator owns, but it used to be served on the tenant data
// plane and authorized on `ai:admin` alone — which the seeded `tenant-admin` role's
// "*" satisfied, so it was reachable from inside a tenant. The lane is derived from
// the area (see isIdentityArea), so no call here opts into it by hand.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/ai-inference-admin';
import type {
  AiProvidersQuery,
  AiProviderQuery,
  AiProviderTierGrantsQuery,
  AiProviderTenantGrantsQuery,
  AiFunctionsQuery,
  AiFunctionAssignmentsQuery,
  InferenceRequest,
} from '@/gql/ai-inference-admin/graphql';

// Public types derive from the generated operation results so they can never drift
// from the schema.
export type AiProviderListItem = AiProvidersQuery['aiProviders']['results'][number];
export type AiProviderSearchResults = AiProvidersQuery['aiProviders'];
export type AiProvider = NonNullable<AiProviderQuery['aiProvider']>;
export type AiProviderTierGrant = AiProviderTierGrantsQuery['aiProviderTierGrants'][number];
export type AiProviderTenantGrant =
  AiProviderTenantGrantsQuery['aiProviderTenantGrants'][number];
export type AiFunction = AiFunctionsQuery['aiFunctions'][number];
export type AiFunctionAssignment =
  AiFunctionAssignmentsQuery['aiFunctionAssignments'][number];

// ── Queries ─────────────────────────────────────────────────────────────

// The list omits `params` and `endpoint` — the table only needs identity + status.
const AI_PROVIDERS = graphql(`
  query AiProviders($criteria: AiProviderSearchCriteria!) {
    aiProviders(criteria: $criteria) {
      results {
        token
        name
        kind
        model
        enabled
        hasSecret
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listAiProviders(opts: {
  pageNumber: number;
  pageSize: number;
  kind?: string;
}): Promise<AiProviderSearchResults> {
  const data = await gql('ai-inference/admin', AI_PROVIDERS, {
    criteria: {
      pageNumber: opts.pageNumber,
      pageSize: opts.pageSize,
      kind: opts.kind ?? null,
    },
  });
  return data.aiProviders;
}

const AI_PROVIDER_BY_TOKEN = graphql(`
  query AiProvider($token: String!) {
    aiProvider(token: $token) {
      id
      token
      name
      description
      kind
      endpoint
      model
      params
      enabled
      hasSecret
      updatedAt
    }
  }
`);

export async function getAiProvider(token: string): Promise<AiProvider | null> {
  const data = await gql('ai-inference/admin', AI_PROVIDER_BY_TOKEN, { token });
  return data.aiProvider ?? null;
}

const AI_PROVIDER_KINDS = graphql(`
  query AiProviderKinds {
    aiProviderKinds
  }
`);

export async function listAiProviderKinds(): Promise<string[]> {
  const data = await gql('ai-inference/admin', AI_PROVIDER_KINDS);
  return data.aiProviderKinds;
}

// The packaging matrix (ADR-065 decision 10): every tier→provider offer on the
// instance, each carrying whether it is that tier's marked default.
//
// It includes grants naming a tier the catalog no longer has. That is deliberate on the
// server (ai-inference cannot validate a tier token — the catalog lives on
// user-management's identity-only admin plane and this service holds a service token),
// so an unknown grant is inert rather than rejected at write. Visibility is what
// replaces validation: the packaging screen renders those grants as unknown instead of
// filtering them away, because this query is the only door that can reveal one.
const AI_PROVIDER_TIER_GRANTS = graphql(`
  query AiProviderTierGrants {
    aiProviderTierGrants {
      tier
      isDefault
      provider {
        token
        name
        enabled
      }
    }
  }
`);

export async function listAiProviderTierGrants(): Promise<AiProviderTierGrant[]> {
  const data = await gql('ai-inference/admin', AI_PROVIDER_TIER_GRANTS);
  return data.aiProviderTierGrants;
}

// One tenant's additive grants (ADR-065 decision 7): models it may use over and above
// what its tier offers. Used, alongside the tier grants, to compute a tenant's menu on
// the operator console — the same union the server resolves (model/grant.go MenuForTenant),
// composed here from facts the operator already sees rather than a new tenant-plane read.
const AI_PROVIDER_TENANT_GRANTS = graphql(`
  query AiProviderTenantGrants($tenant: String!) {
    aiProviderTenantGrants(tenant: $tenant) {
      tenant
      provider {
        token
        name
        enabled
      }
    }
  }
`);

export async function listAiProviderTenantGrants(
  tenant: string,
): Promise<AiProviderTenantGrant[]> {
  const data = await gql('ai-inference/admin', AI_PROVIDER_TENANT_GRANTS, { tenant });
  return data.aiProviderTenantGrants;
}

// ── AI-function assignments (ADR-065 S5c′) ──────────────────────────────

// The platform's AI-function vocabulary — the jobs a tenant assigns a model to. GA
// declares rule-drafting, solution-drafting and console-assistant; the picker renders one row per function.
const AI_FUNCTIONS = graphql(`
  query AiFunctions {
    aiFunctions {
      token
      name
      description
    }
  }
`);

export async function listAiFunctions(): Promise<AiFunction[]> {
  const data = await gql('ai-inference/admin', AI_FUNCTIONS);
  return data.aiFunctions;
}

// One tenant's stored per-function model choices. Lists what the tenant CHOSE, including a
// choice it is no longer entitled to — the operator surface shows a stale assignment so it
// can be seen and fixed; resolution (not this query) applies entitlement.
const AI_FUNCTION_ASSIGNMENTS = graphql(`
  query AiFunctionAssignments($tenant: String!) {
    aiFunctionAssignments(tenant: $tenant) {
      function
      provider {
        token
        name
        enabled
      }
    }
  }
`);

export async function listAiFunctionAssignments(
  tenant: string,
): Promise<AiFunctionAssignment[]> {
  const data = await gql('ai-inference/admin', AI_FUNCTION_ASSIGNMENTS, { tenant });
  return data.aiFunctionAssignments;
}

// ── Mutations ───────────────────────────────────────────────────────────

const CREATE_AI_PROVIDER = graphql(`
  mutation CreateAiProvider($request: AiProviderCreateRequest!) {
    createAiProvider(request: $request) {
      token
    }
  }
`);

// A `secret` of undefined means "no key yet"; a non-empty string seals one.
export async function createAiProvider(opts: {
  token: string;
  name?: string;
  description?: string;
  kind: string;
  endpoint?: string;
  model: string;
  params?: string;
  enabled: boolean;
  secret?: string;
}): Promise<{ token: string }> {
  const data = await gql('ai-inference/admin', CREATE_AI_PROVIDER, {
    request: {
      token: opts.token,
      name: opts.name ?? null,
      description: opts.description ?? null,
      kind: opts.kind,
      endpoint: opts.endpoint ?? null,
      model: opts.model,
      params: opts.params ?? null,
      enabled: opts.enabled,
      secret: opts.secret ?? null,
    },
  });
  return data.createAiProvider;
}

// updateAiProvider is a PARTIAL update. Every field is three-state: leave it
// `undefined` to say nothing about it (the stored value is kept), pass `null` to clear
// it, or pass a value to set it.
//
// 🔴 `undefined` AND `null` ARE NOW DIFFERENT REQUESTS, which is the whole point of the
// conversion and the one thing to get right at a call site. Under the previous
// full-replace shape every field was written unconditionally, so `?? null` was the
// idiom everywhere and a field the caller had nothing to say about was cleared. Do NOT
// reintroduce `?? null` here: it turns "unchanged" into "clear this".
//
// `kind`, `model` and `enabled` sit on NOT NULL columns and REFUSE a null — send a
// value or say nothing. `secret` follows the store's write-only contract: omit it to
// PRESERVE the stored key, send a value to ROTATE it, or send null (or "") to DELETE
// it. A provider's GRANTS are not changed here. expectedUpdatedAt is the
// optimistic-concurrency precondition: pass the updatedAt the editor loaded so a save
// fails (CONFLICT) if another writer changed the provider since.
const UPDATE_AI_PROVIDER = graphql(`
  mutation UpdateAiProvider(
    $token: String!
    $request: AiProviderUpdateRequest!
    $expectedUpdatedAt: String
  ) {
    updateAiProvider(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {
      token
      updatedAt
    }
  }
`);

export async function updateAiProvider(
  token: string,
  input: {
    // undefined ⇒ leave alone, null ⇒ clear, value ⇒ set.
    name?: string | null;
    description?: string | null;
    // Required columns: undefined ⇒ leave alone, value ⇒ set. A null is refused.
    kind?: string;
    endpoint?: string | null;
    model?: string;
    params?: string | null;
    enabled?: boolean;
    // undefined ⇒ preserve, null ⇒ delete, value ⇒ rotate.
    secret?: string | null;
    expectedUpdatedAt?: string | null;
  },
): Promise<{ token: string; updatedAt: string | null }> {
  const { expectedUpdatedAt, ...request } = input;
  const data = await gql('ai-inference/admin', UPDATE_AI_PROVIDER, {
    token,
    // The rest object is forwarded as-is so a key the caller never set stays ABSENT on
    // the wire. Rebuilding it field by field is what would reintroduce `?? null`.
    request,
    expectedUpdatedAt: expectedUpdatedAt ?? null,
  });
  return data.updateAiProvider;
}

// renameAiProvider changes a provider's token and nothing else. It is the capability
// updateAiProvider's payload token used to carry: a blank newToken is refused, renaming
// to the current token is an idempotent success, and a token another provider holds is
// refused by name. The API key, the tier grants and every tenant's function assignment
// are keyed by the provider's immutable id, so none of them is orphaned.
const RENAME_AI_PROVIDER = graphql(`
  mutation RenameAiProvider($token: String!, $newToken: String!) {
    renameAiProvider(token: $token, newToken: $newToken) {
      token
      updatedAt
    }
  }
`);

export async function renameAiProvider(
  token: string,
  newToken: string,
): Promise<{ token: string; updatedAt: string | null }> {
  const data = await gql('ai-inference/admin', RENAME_AI_PROVIDER, { token, newToken });
  return data.renameAiProvider;
}

const DELETE_AI_PROVIDER = graphql(`
  mutation DeleteAiProvider($token: String!) {
    deleteAiProvider(token: $token)
  }
`);

export async function deleteAiProvider(token: string): Promise<boolean> {
  const data = await gql('ai-inference/admin', DELETE_AI_PROVIDER, { token });
  return data.deleteAiProvider;
}

// ── Packaging: grants and tier defaults (ADR-065 decision 10) ───────────

// GRANTING AND DEFAULTING ARE SEPARATE CALLS, AND THIS FILE MUST KEEP THEM SEPARATE.
// grantAiProviderToTier carries no makeDefault argument by design: fusing the two made
// the default a property of the grant call, which is how a later grant could silently
// overturn an operator's explicit "no default" (the bug shipped five times — see
// model/grant.go). Do not add a convenience wrapper here that grants and marks in one
// function; the packaging screen issues both, visibly, from one operator gesture, which
// is where that convenience belongs.

const GRANT_AI_PROVIDER_TO_TIER = graphql(`
  mutation GrantAiProviderToTier($tier: String!, $provider: String!) {
    grantAiProviderToTier(tier: $tier, provider: $provider)
  }
`);

// Offers a provider to every tenant at the tier — an entitlement, and nothing about
// which model anything uses. Idempotent; never marks a default, not even for a tier's
// first grant.
export async function grantAiProviderToTier(tier: string, provider: string): Promise<boolean> {
  const data = await gql('ai-inference/admin', GRANT_AI_PROVIDER_TO_TIER, { tier, provider });
  return data.grantAiProviderToTier;
}

const REVOKE_AI_PROVIDER_FROM_TIER = graphql(`
  mutation RevokeAiProviderFromTier($tier: String!, $provider: String!) {
    revokeAiProviderFromTier(tier: $tier, provider: $provider)
  }
`);

// Withdraws a tier's offer. Returns whether a grant was removed. Revoking the tier's
// DEFAULT leaves the tier with none — nothing is promoted in its place, so every tenant
// at the tier that never chose a model resolves to no model. The caller confirms first.
export async function revokeAiProviderFromTier(tier: string, provider: string): Promise<boolean> {
  const data = await gql('ai-inference/admin', REVOKE_AI_PROVIDER_FROM_TIER, { tier, provider });
  return data.revokeAiProviderFromTier;
}

const SET_AI_TIER_DEFAULT = graphql(`
  mutation SetAiTierDefault($tier: String!, $provider: String!) {
    setAiTierDefault(tier: $tier, provider: $provider)
  }
`);

// Marks an ALREADY-GRANTED provider as the tier's default. Refused when the pair is not
// granted — it never creates the grant as a side effect, so the screen must grant first
// and mark second.
export async function setAiTierDefault(tier: string, provider: string): Promise<boolean> {
  const data = await gql('ai-inference/admin', SET_AI_TIER_DEFAULT, { tier, provider });
  return data.setAiTierDefault;
}

const CLEAR_AI_TIER_DEFAULT = graphql(`
  mutation ClearAiTierDefault($tier: String!) {
    clearAiTierDefault(tier: $tier)
  }
`);

// Marks none of the tier's grants default, leaving every grant in place. Idempotent.
// A legitimate package, not a broken state: afterwards the tier's tenants must each
// choose a model explicitly.
export async function clearAiTierDefault(tier: string): Promise<boolean> {
  const data = await gql('ai-inference/admin', CLEAR_AI_TIER_DEFAULT, { tier });
  return data.clearAiTierDefault;
}

// ── Per-function model assignment (ADR-065 S5c′) ────────────────────────

const SET_AI_FUNCTION_MODEL = graphql(`
  mutation SetAiFunctionModel($tenant: String!, $function: String!, $provider: String!) {
    setAiFunctionModel(tenant: $tenant, function: $function, provider: $provider)
  }
`);

// Assign a tenant's model for one function. It does NOT check the tenant's menu — the
// assignment survives a temporary revoke and resolves to no model while off-menu, never
// to a substitute (model/function_api.go). The console offers only on-menu models in the
// picker regardless, so an off-menu choice is not reachable from here in normal use.
export async function setAiFunctionModel(
  tenant: string,
  fn: string,
  provider: string,
): Promise<boolean> {
  const data = await gql('ai-inference/admin', SET_AI_FUNCTION_MODEL, {
    tenant,
    function: fn,
    provider,
  });
  return data.setAiFunctionModel;
}

const CLEAR_AI_FUNCTION_MODEL = graphql(`
  mutation ClearAiFunctionModel($tenant: String!, $function: String!) {
    clearAiFunctionModel(tenant: $tenant, function: $function)
  }
`);

// Clear a tenant's choice for one function; the tenant falls back to its tier's default
// (if the tier marked one and the tenant is still entitled to it). Idempotent.
export async function clearAiFunctionModel(tenant: string, fn: string): Promise<boolean> {
  const data = await gql('ai-inference/admin', CLEAR_AI_FUNCTION_MODEL, {
    tenant,
    function: fn,
  });
  return data.clearAiFunctionModel;
}

// ── Operator smoke test (ai:admin) ──────────────────────────────────────

const TEST_AI_PROVIDER = graphql(`
  mutation TestAiProvider($token: String!, $request: InferenceRequest!) {
    testAiProvider(token: $token, request: $request) {
      candidate
      model
      provider
    }
  }
`);

export type InferenceResult = { candidate: string; model: string; provider: string };

// testAiProvider validates a SPECIFIC provider's endpoint + key with an operator
// prompt, bypassing the tenant-consent gate (it is operator config, not a tenant's
// NL→rule request). Fails when the provider has no resolvable key or the endpoint
// rejects the call.
export async function testAiProvider(
  token: string,
  request: InferenceRequest,
): Promise<InferenceResult> {
  const data = await gql('ai-inference/admin', TEST_AI_PROVIDER, { token, request });
  return data.testAiProvider;
}
