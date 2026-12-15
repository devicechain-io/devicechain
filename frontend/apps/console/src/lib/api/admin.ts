// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations against the instance-scoped admin API (ADR-033),
// served by user-management at /admin/graphql. Every call authenticates with the
// identity token ({ identity: true }) rather than a tenant access token, and is
// authorized server-side on a system authority (superusers hold "*").
//
// Selection sets are inlined per operation (matching user-management.ts:
// fragmentMasking is off in codegen, so fragments would only add unused locals).
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/user-management-admin';
import {
  refusedAsUnserved,
  unservedArgument,
  unservedField,
  unservedInputField,
} from '@/lib/api/rolling-upgrade';
import type {
  IdentitiesQuery,
  TenantsQuery,
  TenantTiersQuery,
  TenantTierCatalogQuery,
  GovernanceDimensionsQuery,
  RolesQuery,
  AdminAuditEventsQuery,
  AdminAuditEventSearchCriteria,
  AdminIdentityCreateRequest,
  AdminRoleCreateRequest,
  AdminRoleUpdateRequest,
  AdminTenantCreateRequest,
  AdminTenantUpdateRequest,
  AdminTenantTierCreateRequest,
  AdminTenantTierUpdateRequest,
  CreateTenantMutation,
  TenantDeletionQuery,
  TenantDeletionsQuery,
  TenantDeletionSearchCriteria,
} from '@/gql/user-management-admin/graphql';

// Public types derive from the generated operation results so they can never
// drift from the schema.
export type AdminIdentity = IdentitiesQuery['identities'][number];
export type AdminMembership = AdminIdentity['memberships'][number];
export type AdminTenant = TenantsQuery['tenants'][number];
export type AdminTenantSetting = AdminTenant['effectiveSettings'][number];
// What the tenant-returning MUTATIONS hand back: the tenant's own record, without
// the resolved effectiveSettings the list query carries. A distinct type because the
// difference is real — a write returns what was written, and re-deriving the whole
// cascade on every mutation would be work for a field no caller of them reads (the
// one screen showing effective settings reloads through listTenants). Callers that
// need the cascade must go read it, not assume a mutation result carries it.
export type AdminTenantRecord = CreateTenantMutation['createTenant'];
export type AdminTenantTier = TenantTiersQuery['tenantTiers'][number];
export type AdminGovernanceDimension = GovernanceDimensionsQuery['governanceDimensions'][number];
export type AdminRole = RolesQuery['roles'][number];
export type AdminAuditEvent = AdminAuditEventsQuery['auditEvents']['results'][number];
export type AdminAuditEventSearchResults = AdminAuditEventsQuery['auditEvents'];

export type {
  AdminAuditEventSearchCriteria,
  TenantDeletionSearchCriteria,
  AdminIdentityCreateRequest,
  AdminRoleCreateRequest,
  AdminRoleUpdateRequest,
  AdminTenantCreateRequest,
  AdminTenantUpdateRequest,
  AdminTenantTierCreateRequest,
  AdminTenantTierUpdateRequest,
};

// Which level of the ADR-065 cascade produced an effective setting. Mirrors
// iam.SettingSource on the server; the schema carries it as a String rather than an
// enum (the codebase has no enum precedent), so the values are named once here
// rather than spelled at each comparison.
export const SETTING_SOURCE = {
  override: 'override',
  tier: 'tier',
  platformDefault: 'platform-default',
} as const;

// ── Queries ───────────────────────────────────────────────────────────────

// ── Rolling upgrade: tenant and tier revisions ──────────────────────────
//
// A v1.16 user-management pod serves no `revision` on tenants and tiers, takes no
// `expectedRevision` on their updates and no `expectedOrder` on a tier reorder, and refuses
// any document that names them. Mid-upgrade a request can land on such a pod, so each of
// those operations retries in the older shape on that exact refusal (lib/api/rolling-upgrade).
// A record read from an older pod carries an empty revision, and an edit based on it sends
// no expected revision: that pod could not check one, and a newer one must not be asked to
// match a revision nobody read.
const TENANT_REVISION_REFUSAL = [
  unservedField('AdminTenant', 'revision'),
  unservedInputField('AdminTenantUpdateRequest', 'expectedRevision'),
];
const TIER_REVISION_REFUSAL = [
  unservedField('AdminTenantTier', 'revision'),
  unservedInputField('AdminTenantTierUpdateRequest', 'expectedRevision'),
];

function withoutRevision<T extends object>(record: T): T & { revision: string } {
  return { ...record, revision: '' };
}

function withExpectedRevision<T extends { expectedRevision?: string | null }>(request: T): T {
  return request.expectedRevision === '' ? withoutExpectedRevision(request) : request;
}

function withoutExpectedRevision<T extends { expectedRevision?: string | null }>(request: T): T {
  const { expectedRevision: _unserved, ...rest } = request;
  return rest as T;
}

const IDENTITIES = graphql(`
  query Identities {
    identities {
      id
      email
      firstName
      lastName
      enabled
      systemRoles
      # Whether the identity has two-factor authentication on (a password sign-in asks for a code).
      mfaEnabled
      memberships {
        tenant
        enabled
        roles
      }
      createdAt
      updatedAt
    }
  }
`);

export async function listIdentities(): Promise<AdminIdentity[]> {
  const data = await gql('user-management/admin', IDENTITIES, undefined, { identity: true });
  return data.identities;
}

// Everything the tenant list reads except `revision`, which a v1.16 user-management pod
// does not serve. Every tenant document below selects it through a fragment so the shape
// with and without the revision cannot drift apart.
graphql(`
  fragment AdminTenantListFields on AdminTenant {
    id
    token
    name
    enabled
    # The deletion lifecycle. Deleting a tenant does not remove it on the spot: the
    # row survives while its data is reclaimed across every functional area, holding
    # its token so nothing can be created at it in the meantime — every area stores
    # that tenant's rows under the token, and a tenant created at it too early would
    # inherit them. The row (and the token) go once the reclamation finishes.
    purgeState
    purgeEpoch
    # Whether the tenant's people must sign in through single sign-on.
    ssoEnforced
    # The tenant's own second-factor requirement, and whether its tier requires one (which
    # no tenant setting can turn off).
    mfaRequired
    mfaRequiredByTier
    tier {
      token
      name
      color
    }
    config
    ingestReadingsPerSecond
    ingestBurst
    outboundCallsPerSecond
    outboundBurst
    aiExternalEnabled
    aiInferenceRequestsPerMinute
    aiInferenceBurst
    provisioningRegistrationsPerSecond
    provisioningBurst
    # 🔴 Selected so the edit form can SHOW them — and, because TenantForm restates
    # every field it renders on every save, so it can carry them over rather than
    # sending a null for a value it never read.
    #
    # This used to be the only thing standing between an unrelated edit and an erased
    # ceiling: updateTenant was a full replace, so a field this query did not read back
    # was a field the next save silently cleared. It was first written here for
    # heldCommandCeiling with shedPriority left out for a release, which is exactly the
    # failure it describes. The server now leaves an omitted field alone, so the
    # failure mode is bounded to the fields the form does render — but a form that
    # renders a field it cannot read back still shows a blank and then clears it, so
    # every override above stays selected.
    heldCommandCeiling
    shedPriority
    geoFencePositionCeiling
    geoFenceCeiling
    geoFencePositionBudget
    # What the tenant is ACTUALLY metered at, with the provenance that makes it
    # readable as tier + delta (ADR-065 decision 7). Resolved server-side by the
    # same cascade the data plane reads its ceilings through — deliberately not
    # recomputed here from the fields above, which would be a second implementation
    # that eventually tells an operator something the platform does not do.
    #
    # Selected only on this query, not on the tenant-returning mutations: the one
    # screen that renders it reads through listTenants and reloads after a write.
    effectiveSettings {
      dimension {
        name
        label
        rateUnit
      }
      rate {
        source
        value
        tier
        override
      }
      burst {
        source
        value
        tier
        override
      }
    }
    effectiveScalarSettings {
      key
      label
      source
      value
      tier
      override
    }
    createdAt
    updatedAt
  }
`);

const TENANTS = graphql(`
  query Tenants {
    tenants {
      ...AdminTenantListFields
      revision
    }
  }
`);

const TENANTS_WITHOUT_REVISION = graphql(`
  query TenantsWithoutRevision {
    tenants {
      ...AdminTenantListFields
    }
  }
`);

export async function listTenants(): Promise<AdminTenant[]> {
  try {
    const data = await gql('user-management/admin', TENANTS, undefined, { identity: true });
    return data.tenants;
  } catch (err) {
    if (!refusedAsUnserved(err, TENANT_REVISION_REFUSAL)) throw err;
  }
  const data = await gql('user-management/admin', TENANTS_WITHOUT_REVISION, undefined, { identity: true });
  return data.tenants.map(withoutRevision);
}

// The governance dimensions the platform declares (ADR-023). Enumerated from the
// server rather than listed here, so the tier editor offers exactly the settings a
// tier may carry: a fourth dimension becomes configurable the day it is declared,
// instead of shipping a ceiling no operator can see or set.
const GOVERNANCE_DIMENSIONS = graphql(`
  query GovernanceDimensions {
    governanceDimensions {
      name
      label
      rateField
      burstField
      rateUnit
    }
  }
`);

export async function listGovernanceDimensions(): Promise<AdminGovernanceDimension[]> {
  const data = await gql('user-management/admin', GOVERNANCE_DIMENSIONS, undefined, { identity: true });
  return data.governanceDimensions;
}

// The tier catalog (ADR-065) — the operator-defined packaging a tenant is created
// at. tenantCount is deliberately not selected here: this feeds the tenant form's
// picker, which only needs the vocabulary, and asking for the count would run a
// query per tier to render a dropdown.
const TENANT_TIERS = graphql(`
  query TenantTiers {
    tenantTiers {
      id
      token
      name
      description
      color
      displayOrder
    }
  }
`);

export async function listTenantTiers(): Promise<AdminTenantTier[]> {
  const data = await gql('user-management/admin', TENANT_TIERS, undefined, { identity: true });
  return data.tenantTiers;
}

// The tier catalog as the MANAGEMENT screen needs it: settings and tenant count on
// top of the picker's vocabulary. Kept separate from TENANT_TIERS above rather than
// widening it — tenantCount runs a query per tier, which the tenant form's dropdown
// should not pay for.
// A tier as the management screen and the tier mutations return it, except `revision`,
// which a v1.16 user-management pod does not serve.
graphql(`
  fragment AdminTenantTierDetailFields on AdminTenantTier {
    id
    token
    name
    description
    config
    color
    displayOrder
    tenantCount
    createdAt
    updatedAt
  }
`);

const TENANT_TIER_CATALOG = graphql(`
  query TenantTierCatalog {
    tenantTiers {
      ...AdminTenantTierDetailFields
      revision
    }
  }
`);

const TENANT_TIER_CATALOG_WITHOUT_REVISION = graphql(`
  query TenantTierCatalogWithoutRevision {
    tenantTiers {
      ...AdminTenantTierDetailFields
    }
  }
`);

export type AdminTenantTierDetail = TenantTierCatalogQuery['tenantTiers'][number];

/** One tenant deletion record with its per-store ledger (ADR-077). */
export type AdminTenantDeletion = NonNullable<TenantDeletionQuery['tenantDeletion']>;
/** One storage system's line in a deletion's ledger. */
export type AdminTenantDeletionStore = AdminTenantDeletion['stores'][number];
/** One page of the deletion history, with the span it was taken from. */
export type TenantDeletionSearchResults = TenantDeletionsQuery['tenantDeletions'];

export async function listTenantTierCatalog(): Promise<AdminTenantTierDetail[]> {
  try {
    const data = await gql('user-management/admin', TENANT_TIER_CATALOG, undefined, { identity: true });
    return data.tenantTiers;
  } catch (err) {
    if (!refusedAsUnserved(err, TIER_REVISION_REFUSAL)) throw err;
  }
  const data = await gql('user-management/admin', TENANT_TIER_CATALOG_WITHOUT_REVISION, undefined, { identity: true });
  return data.tenantTiers.map(withoutRevision);
}

const CREATE_TENANT_TIER = graphql(`
  mutation CreateTenantTier($request: AdminTenantTierCreateRequest!) {
    createTenantTier(request: $request) {
      ...AdminTenantTierDetailFields
      revision
    }
  }
`);

const CREATE_TENANT_TIER_WITHOUT_REVISION = graphql(`
  mutation CreateTenantTierWithoutRevision($request: AdminTenantTierCreateRequest!) {
    createTenantTier(request: $request) {
      ...AdminTenantTierDetailFields
    }
  }
`);

export async function createTenantTier(request: AdminTenantTierCreateRequest): Promise<AdminTenantTierDetail> {
  try {
    const data = await gql('user-management/admin', CREATE_TENANT_TIER, { request }, { identity: true });
    return data.createTenantTier;
  } catch (err) {
    // Refused before it ran: a validation error means no tier was created.
    if (!refusedAsUnserved(err, TIER_REVISION_REFUSAL)) throw err;
  }
  const data = await gql('user-management/admin', CREATE_TENANT_TIER_WITHOUT_REVISION, { request }, { identity: true });
  return withoutRevision(data.createTenantTier);
}

const UPDATE_TENANT_TIER = graphql(`
  mutation UpdateTenantTier($token: String!, $request: AdminTenantTierUpdateRequest!) {
    updateTenantTier(token: $token, request: $request) {
      ...AdminTenantTierDetailFields
      revision
    }
  }
`);

const UPDATE_TENANT_TIER_WITHOUT_REVISION = graphql(`
  mutation UpdateTenantTierWithoutRevision($token: String!, $request: AdminTenantTierUpdateRequest!) {
    updateTenantTier(token: $token, request: $request) {
      ...AdminTenantTierDetailFields
    }
  }
`);

// A PARTIAL update: an omitted field is left alone, an explicit `null` clears it, a
// value sets it.
//
// The asymmetry this used to carry is gone. `config` alone used to be a patch while
// name/description were a full replace, because a rename that dropped config would
// silently re-price every tenant at the tier within a minute — too destructive to reach
// by omission. Every field has the absent state now, so config needs no exception, and
// `null` on it means "clear the tier's settings" rather than "leave them alone".
export async function updateTenantTier(
  token: string,
  request: AdminTenantTierUpdateRequest,
): Promise<AdminTenantTierDetail> {
  const sent = withExpectedRevision(request);
  try {
    const data = await gql('user-management/admin', UPDATE_TENANT_TIER, { token, request: sent }, { identity: true });
    return data.updateTenantTier;
  } catch (err) {
    if (!refusedAsUnserved(err, TIER_REVISION_REFUSAL)) throw err;
  }
  // An older pod has no revision to check, so the edit is sent as that release sent it.
  const data = await gql(
    'user-management/admin',
    UPDATE_TENANT_TIER_WITHOUT_REVISION,
    { token, request: withoutExpectedRevision(request) },
    { identity: true },
  );
  return withoutRevision(data.updateTenantTier);
}

const DELETE_TENANT_TIER = graphql(`
  mutation DeleteTenantTier($token: String!) {
    deleteTenantTier(token: $token)
  }
`);

// Delete a tier; returns whether one was removed. Refused by the server while any
// tenant is still packaged at it — a tenant's tier is a required FK, so there is no
// un-tiered state to strand them in.
export async function deleteTenantTier(token: string): Promise<boolean> {
  const data = await gql('user-management/admin', DELETE_TENANT_TIER, { token }, { identity: true });
  return data.deleteTenantTier;
}

// The tier color palette (ADR-065 S5c): the closed set of tokens a tier's color may be,
// so the picker offers exactly what the server validates on write. Static for a build.
const TIER_COLOR_PALETTE = graphql(`
  query TierColorPalette {
    tierColorPalette {
      colors
    }
  }
`);

export async function listTierColorPalette(): Promise<string[]> {
  const data = await gql('user-management/admin', TIER_COLOR_PALETTE, undefined, { identity: true });
  return data.tierColorPalette.colors;
}

const REORDER_TENANT_TIERS = graphql(`
  mutation ReorderTenantTiers($orderedTokens: [String!]!, $expectedOrder: [String!]!) {
    reorderTenantTiers(orderedTokens: $orderedTokens, expectedOrder: $expectedOrder) {
      id
      token
      displayOrder
    }
  }
`);

const REORDER_TENANT_TIERS_WITHOUT_EXPECTED_ORDER = graphql(`
  mutation ReorderTenantTiersWithoutExpectedOrder($orderedTokens: [String!]!) {
    reorderTenantTiers(orderedTokens: $orderedTokens) {
      id
      token
      displayOrder
    }
  }
`);

const EXPECTED_ORDER_REFUSAL = [unservedArgument('Mutation', 'reorderTenantTiers', 'expectedOrder')];

// Set the operator's listing order for the whole catalog. orderedTokens MUST be exactly
// the current tiers — the server refuses a stale set (one missing a tier just added, or
// naming one just deleted) rather than silently dropping it, which is a free
// optimistic-concurrency guard. Presentation only. Returns the tiers in the new order.
export async function reorderTenantTiers(
  orderedTokens: string[],
  expectedOrder: string[],
): Promise<{ token: string; displayOrder: number }[]> {
  try {
    const data = await gql(
      'user-management/admin',
      REORDER_TENANT_TIERS,
      { orderedTokens, expectedOrder },
      { identity: true },
    );
    return data.reorderTenantTiers;
  } catch (err) {
    if (!refusedAsUnserved(err, EXPECTED_ORDER_REFUSAL)) throw err;
  }
  // An older pod still refuses a token set that is not exactly the current tiers.
  const data = await gql(
    'user-management/admin',
    REORDER_TENANT_TIERS_WITHOUT_EXPECTED_ORDER,
    { orderedTokens },
    { identity: true },
  );
  return data.reorderTenantTiers;
}

const ROLES = graphql(`
  query Roles($scope: String) {
    roles(scope: $scope) {
      id
      scope
      token
      name
      description
      authorities
      createdAt
      updatedAt
    }
  }
`);

export async function listRoles(scope?: 'system' | 'tenant'): Promise<AdminRole[]> {
  const data = await gql('user-management/admin', ROLES, { scope }, { identity: true });
  return data.roles;
}

const AUDIT_EVENTS = graphql(`
  query AdminAuditEvents($criteria: AdminAuditEventSearchCriteria!) {
    auditEvents(criteria: $criteria) {
      results {
        id
        occurredTime
        category
        tenant
        actor
        operation
        tableName
        entityPk
        entityLabel
        rowsAffected
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

// List the instance's user-management audit journal (auth events + identity /
// role / tenant administration), newest first. Instance-wide (cross-tenant);
// requires audit:read (superusers hold "*").
export async function listAdminAuditEvents(
  criteria: AdminAuditEventSearchCriteria,
): Promise<AdminAuditEventSearchResults> {
  const data = await gql('user-management/admin', AUDIT_EVENTS, { criteria }, { identity: true });
  return data.auditEvents;
}

const AUTHORITIES = graphql(`
  query Authorities($scope: String) {
    authorities(scope: $scope)
  }
`);

// listAuthorities returns the authority vocabulary so role forms can offer a
// checklist instead of free-text authority strings. Pass the role's scope to get
// only what a role at that scope may GRANT: an authority's tier and a role's scope
// must agree (ADR-065), so an unscoped checklist would offer a tenant role
// `ai:admin` and let the operator find out from a save error. Omit it for the whole
// vocabulary.
export async function listAuthorities(scope?: 'system' | 'tenant'): Promise<string[]> {
  const data = await gql('user-management/admin', AUTHORITIES, { scope: scope ?? null }, { identity: true });
  return data.authorities;
}

// ── Identity mutations ──────────────────────────────────────────────────
//
// Every identity-returning mutation selects the same identity shape as the
// Identities query, so the caller can refresh its row from the result.

const CREATE_IDENTITY = graphql(`
  mutation CreateIdentity($request: AdminIdentityCreateRequest!) {
    createIdentity(request: $request) {
      id
      email
      firstName
      lastName
      enabled
      systemRoles
      mfaEnabled
      memberships {
        tenant
        enabled
        roles
      }
      createdAt
      updatedAt
    }
  }
`);

export async function createIdentity(request: AdminIdentityCreateRequest): Promise<AdminIdentity> {
  const data = await gql('user-management/admin', CREATE_IDENTITY, { request }, { identity: true });
  return data.createIdentity;
}

const SET_IDENTITY_ENABLED = graphql(`
  mutation SetIdentityEnabled($email: String!, $enabled: Boolean!) {
    setIdentityEnabled(email: $email, enabled: $enabled) {
      id
      email
      firstName
      lastName
      enabled
      systemRoles
      mfaEnabled
      memberships {
        tenant
        enabled
        roles
      }
      createdAt
      updatedAt
    }
  }
`);

export async function setIdentityEnabled(email: string, enabled: boolean): Promise<AdminIdentity> {
  const data = await gql('user-management/admin', SET_IDENTITY_ENABLED, { email, enabled }, { identity: true });
  return data.setIdentityEnabled;
}

const SET_SYSTEM_ROLES = graphql(`
  mutation SetSystemRoles($email: String!, $roleTokens: [String!]!) {
    setSystemRoles(email: $email, roleTokens: $roleTokens) {
      id
      email
      firstName
      lastName
      enabled
      systemRoles
      mfaEnabled
      memberships {
        tenant
        enabled
        roles
      }
      createdAt
      updatedAt
    }
  }
`);

export async function setSystemRoles(email: string, roleTokens: string[]): Promise<AdminIdentity> {
  const data = await gql('user-management/admin', SET_SYSTEM_ROLES, { email, roleTokens }, { identity: true });
  return data.setSystemRoles;
}

const SET_PASSWORD = graphql(`
  mutation SetPassword($email: String!, $password: String!) {
    setPassword(email: $email, password: $password) {
      id
      email
      enabled
    }
  }
`);

export async function setPassword(email: string, password: string): Promise<{ id: string; email: string; enabled: boolean }> {
  const data = await gql('user-management/admin', SET_PASSWORD, { email, password }, { identity: true });
  return data.setPassword;
}

const DELETE_IDENTITY = graphql(`
  mutation DeleteIdentity($email: String!) {
    deleteIdentity(email: $email)
  }
`);

export async function deleteIdentity(email: string): Promise<boolean> {
  const data = await gql('user-management/admin', DELETE_IDENTITY, { email }, { identity: true });
  return data.deleteIdentity;
}

// ── Membership mutations ────────────────────────────────────────────────

const ADD_MEMBERSHIP = graphql(`
  mutation AddMembership($email: String!, $tenant: String!, $roleTokens: [String!]!) {
    addMembership(email: $email, tenant: $tenant, roleTokens: $roleTokens) {
      id
      email
      memberships {
        tenant
        enabled
        roles
      }
    }
  }
`);

export async function addMembership(email: string, tenant: string, roleTokens: string[]): Promise<AdminIdentity['memberships']> {
  const data = await gql('user-management/admin', ADD_MEMBERSHIP, { email, tenant, roleTokens }, { identity: true });
  return data.addMembership.memberships;
}

const SET_MEMBERSHIP_ROLES = graphql(`
  mutation SetMembershipRoles($email: String!, $tenant: String!, $roleTokens: [String!]!) {
    setMembershipRoles(email: $email, tenant: $tenant, roleTokens: $roleTokens) {
      id
      email
      memberships {
        tenant
        enabled
        roles
      }
    }
  }
`);

export async function setMembershipRoles(email: string, tenant: string, roleTokens: string[]): Promise<AdminIdentity['memberships']> {
  const data = await gql('user-management/admin', SET_MEMBERSHIP_ROLES, { email, tenant, roleTokens }, { identity: true });
  return data.setMembershipRoles.memberships;
}

const SET_MEMBERSHIP_ENABLED = graphql(`
  mutation SetMembershipEnabled($email: String!, $tenant: String!, $enabled: Boolean!) {
    setMembershipEnabled(email: $email, tenant: $tenant, enabled: $enabled) {
      id
      email
      memberships {
        tenant
        enabled
        roles
      }
    }
  }
`);

export async function setMembershipEnabled(email: string, tenant: string, enabled: boolean): Promise<AdminIdentity['memberships']> {
  const data = await gql('user-management/admin', SET_MEMBERSHIP_ENABLED, { email, tenant, enabled }, { identity: true });
  return data.setMembershipEnabled.memberships;
}

const REMOVE_MEMBERSHIP = graphql(`
  mutation RemoveMembership($email: String!, $tenant: String!) {
    removeMembership(email: $email, tenant: $tenant) {
      id
      email
      memberships {
        tenant
        enabled
        roles
      }
    }
  }
`);

export async function removeMembership(email: string, tenant: string): Promise<AdminIdentity['memberships']> {
  const data = await gql('user-management/admin', REMOVE_MEMBERSHIP, { email, tenant }, { identity: true });
  return data.removeMembership.memberships;
}

// ── Role mutations ──────────────────────────────────────────────────────

const CREATE_ROLE = graphql(`
  mutation CreateRole($request: AdminRoleCreateRequest!) {
    createRole(request: $request) {
      id
      scope
      token
      name
      description
      authorities
      createdAt
      updatedAt
    }
  }
`);

export async function createRole(request: AdminRoleCreateRequest): Promise<AdminRole> {
  const data = await gql('user-management/admin', CREATE_ROLE, { request }, { identity: true });
  return data.createRole;
}

const UPDATE_ROLE = graphql(`
  mutation UpdateRole($scope: String!, $token: String!, $request: AdminRoleUpdateRequest!) {
    updateRole(scope: $scope, token: $token, request: $request) {
      id
      scope
      token
      name
      description
      authorities
      createdAt
      updatedAt
    }
  }
`);

// A PARTIAL update, addressed by the (scope, token) PAIR — a role's identity is both,
// so "operator" at system scope and "operator" at tenant scope are different roles.
// An omitted field is left alone; `authorities: null` (or `[]`) empties the set, which
// the server allows here because createRole allows a role that grants nothing.
export async function updateRole(
  scope: string,
  token: string,
  request: AdminRoleUpdateRequest,
): Promise<AdminRole> {
  const data = await gql('user-management/admin', UPDATE_ROLE, { scope, token, request }, { identity: true });
  return data.updateRole;
}

const DELETE_ROLE = graphql(`
  mutation DeleteRole($scope: String!, $token: String!) {
    deleteRole(scope: $scope, token: $token)
  }
`);

export async function deleteRole(scope: string, token: string): Promise<boolean> {
  const data = await gql('user-management/admin', DELETE_ROLE, { scope, token }, { identity: true });
  return data.deleteRole;
}

// ── Tenant mutations ────────────────────────────────────────────────────

// A tenant as the tenant mutations return it, except `revision`, which a v1.16
// user-management pod does not serve.
graphql(`
  fragment AdminTenantRecordFields on AdminTenant {
    id
    token
    name
    enabled
    tier {
      token
      name
      color
    }
    config
    ingestReadingsPerSecond
    ingestBurst
    outboundCallsPerSecond
    outboundBurst
    aiExternalEnabled
    aiInferenceRequestsPerMinute
    aiInferenceBurst
    provisioningRegistrationsPerSecond
    provisioningBurst
    heldCommandCeiling
    shedPriority
    geoFencePositionCeiling
    geoFenceCeiling
    geoFencePositionBudget
    createdAt
    updatedAt
  }
`);

const CREATE_TENANT = graphql(`
  mutation CreateTenant($request: AdminTenantCreateRequest!) {
    createTenant(request: $request) {
      ...AdminTenantRecordFields
      revision
    }
  }
`);

const CREATE_TENANT_WITHOUT_REVISION = graphql(`
  mutation CreateTenantWithoutRevision($request: AdminTenantCreateRequest!) {
    createTenant(request: $request) {
      ...AdminTenantRecordFields
    }
  }
`);

// 🔴 `Required<…>` IS STILL ON CREATE AND IS DELIBERATELY OFF THE UPDATES.
//
// It makes an OMITTED field a compile error, and it was put on the update wrappers
// because updateTenant was a FULL REPLACE: an omitted override was written as NULL, so
// a caller that forgot one did not "leave it alone", it CLEARED it, with a success
// toast and nothing on screen that changed. That is how shedPriority was erased on
// every unrelated tenant edit for a release.
//
// The server no longer works that way. An omitted field now leaves the stored value
// alone and only an explicit `null` clears it, so `Required<…>` on an update would be
// the opposite of a safety gate: it would make a PARTIAL update — the whole point of
// the conversion — unexpressible from this SDK, and it would turn the newly SAFE
// failure mode (a field the console does not know about is left alone) back into a
// compile error demanding the caller state a value for something it cannot see.
//
// It stays on CREATE, where the reasoning is unchanged and is its own: a create has no
// stored value to preserve, so an omission is a field that never gets set, and forcing
// the form to name all of them is what stops a new override shipping with a blank the
// operator was never shown. Note the asymmetry is now real rather than incidental —
// TenantForm builds a payload for both paths, so the create gate is also what keeps the
// shared object honest.
//
// 🔴 WHAT NEITHER GATE EVER PROVED IS THE RIGHT VALUE, and that has not changed: `null`
// compiles, and `null` is still the erasure. TenantForm.test.tsx is what covers it, by
// loading a tenant that HAS an override, editing something unrelated, and asserting the
// value survives — and it is now the load-bearing one of the two.
export async function createTenant(request: Required<AdminTenantCreateRequest>): Promise<AdminTenantRecord> {
  try {
    const data = await gql('user-management/admin', CREATE_TENANT, { request }, { identity: true });
    return data.createTenant;
  } catch (err) {
    // Refused before it ran: a validation error means no tenant was created.
    if (!refusedAsUnserved(err, TENANT_REVISION_REFUSAL)) throw err;
  }
  const data = await gql('user-management/admin', CREATE_TENANT_WITHOUT_REVISION, { request }, { identity: true });
  return withoutRevision(data.createTenant);
}

const UPDATE_TENANT = graphql(`
  mutation UpdateTenant($token: String!, $request: AdminTenantUpdateRequest!) {
    updateTenant(token: $token, request: $request) {
      ...AdminTenantRecordFields
      revision
    }
  }
`);

const UPDATE_TENANT_WITHOUT_REVISION = graphql(`
  mutation UpdateTenantWithoutRevision($token: String!, $request: AdminTenantUpdateRequest!) {
    updateTenant(token: $token, request: $request) {
      ...AdminTenantRecordFields
    }
  }
`);

// A PARTIAL update: an omitted field is left alone, an explicit `null` clears it, a
// value sets it. Not `Required<…>` — see the note above createTenant for why that gate
// belongs on create and would defeat this one.
export async function updateTenant(
  token: string,
  request: AdminTenantUpdateRequest,
): Promise<AdminTenantRecord> {
  const sent = withExpectedRevision(request);
  try {
    const data = await gql('user-management/admin', UPDATE_TENANT, { token, request: sent }, { identity: true });
    return data.updateTenant;
  } catch (err) {
    if (!refusedAsUnserved(err, TENANT_REVISION_REFUSAL)) throw err;
  }
  // An older pod has no revision to check, so the edit is sent as that release sent it.
  const data = await gql(
    'user-management/admin',
    UPDATE_TENANT_WITHOUT_REVISION,
    { token, request: withoutExpectedRevision(request) },
    { identity: true },
  );
  return withoutRevision(data.updateTenant);
}

const SET_TENANT_ENABLED = graphql(`
  mutation SetTenantEnabled($token: String!, $enabled: Boolean!) {
    setTenantEnabled(token: $token, enabled: $enabled) {
      ...AdminTenantRecordFields
      revision
    }
  }
`);

const SET_TENANT_ENABLED_WITHOUT_REVISION = graphql(`
  mutation SetTenantEnabledWithoutRevision($token: String!, $enabled: Boolean!) {
    setTenantEnabled(token: $token, enabled: $enabled) {
      ...AdminTenantRecordFields
    }
  }
`);

export async function setTenantEnabled(token: string, enabled: boolean): Promise<AdminTenantRecord> {
  try {
    const data = await gql('user-management/admin', SET_TENANT_ENABLED, { token, enabled }, { identity: true });
    return data.setTenantEnabled;
  } catch (err) {
    if (!refusedAsUnserved(err, TENANT_REVISION_REFUSAL)) throw err;
  }
  const data = await gql('user-management/admin', SET_TENANT_ENABLED_WITHOUT_REVISION, { token, enabled }, { identity: true });
  return withoutRevision(data.setTenantEnabled);
}

// Requires (or stops requiring) single sign-on for a tenant. The server refuses to turn it
// on while no enabled connection serves the tenant, since that would lock its people out;
// the refusal's text is the server's own and callers show it as written.
const SET_TENANT_SSO_ENFORCED = graphql(`
  mutation SetTenantSsoEnforced($tenant: String!, $enforced: Boolean!) {
    setTenantSsoEnforced(tenant: $tenant, enforced: $enforced) {
      token
      ssoEnforced
    }
  }
`);

export async function setTenantSsoEnforced(
  tenant: string,
  enforced: boolean,
): Promise<{ token: string; ssoEnforced: boolean }> {
  const data = await gql(
    'user-management/admin',
    SET_TENANT_SSO_ENFORCED,
    { tenant, enforced },
    { identity: true },
  );
  return data.setTenantSsoEnforced;
}

// Requires (or stops requiring) a second factor of a tenant's password sign-ins. It cannot
// turn off a requirement the tenant's tier sets: the answer says whether the tier does.
const SET_TENANT_MFA_REQUIRED = graphql(`
  mutation SetTenantMfaRequired($tenant: String!, $required: Boolean!) {
    setTenantMfaRequired(tenant: $tenant, required: $required) {
      token
      mfaRequired
      mfaRequiredByTier
    }
  }
`);

export async function setTenantMfaRequired(
  tenant: string,
  required: boolean,
): Promise<{ token: string; mfaRequired: boolean; mfaRequiredByTier: boolean }> {
  const data = await gql(
    'user-management/admin',
    SET_TENANT_MFA_REQUIRED,
    { tenant, required },
    { identity: true },
  );
  return data.setTenantMfaRequired;
}

// Removes an identity's second factor (a lost phone) and ends its sessions. While the factor
// has failed attempts on record the server wants a new password set in the same step and
// answers MFA_RESET_NEEDS_PASSWORD without changing anything.
const RESET_IDENTITY_MFA = graphql(`
  mutation ResetIdentityMfa($email: String!, $newPassword: String) {
    resetIdentityMfa(email: $email, newPassword: $newPassword) {
      id
      email
      mfaEnabled
    }
  }
`);

export async function resetIdentityMfa(
  email: string,
  newPassword?: string,
): Promise<{ id: string; email: string; mfaEnabled: boolean }> {
  const data = await gql(
    'user-management/admin',
    RESET_IDENTITY_MFA,
    { email, newPassword: newPassword ?? null },
    { identity: true },
  );
  return data.resetIdentityMfa;
}

const DELETE_TENANT = graphql(`
  mutation DeleteTenant($token: String!) {
    deleteTenant(token: $token)
  }
`);

export async function deleteTenant(token: string): Promise<boolean> {
  const data = await gql('user-management/admin', DELETE_TENANT, { token }, { identity: true });
  return data.deleteTenant;
}

// ---------------------------------------------------------------------------
// Tenant deletion records (ADR-077).
//
// A deletion record OUTLIVES its tenant: completing a deletion removes the tenant row,
// and that removal IS the token release. So the history below is instance-level and not a
// field on a tenant — the moment a deletion finishes, the tenant page it would have lived
// on ceases to exist.

const TENANT_DELETION = graphql(`
  query TenantDeletion($token: String!, $epoch: String) {
    tenantDeletion(token: $token, epoch: $epoch) {
      token
      epoch
      completedAt
      rowsErased
      awaiting
      elapsesAt
      blockedBy
      stores {
        store
        complete
        rowsErased
        retaining
        lastError
        note
        attemptedAt
        cleanSince
      }
    }
  }
`);

const TENANT_DELETIONS = graphql(`
  query TenantDeletions($criteria: TenantDeletionSearchCriteria!) {
    tenantDeletions(criteria: $criteria) {
      results {
        token
        epoch
        retainedAuditTenant
        completedAt
        rowsErased
        awaiting
        elapsesAt
        blockedBy
        stores {
          store
          complete
          rowsErased
          retaining
          lastError
          note
          attemptedAt
          cleanSince
        }
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

/**
 * Reads a tenant's deletion record.
 *
 * Omitting the epoch asks for the tenant's IN-FLIGHT deletion, which is what the tenant
 * detail panel wants and is unambiguous because at most one can be in flight at a time.
 * A historical record must name its epoch: the token is released on completion and can be
 * held by a live tenant, so token alone does not identify a deletion.
 *
 * Returns null when there is no such record — including for the first minute or so of a
 * deletion, before the purge coordinator's first pass has written one.
 */
export async function getTenantDeletion(
  token: string,
  epoch?: string,
): Promise<AdminTenantDeletion | null> {
  const data = await gql(
    'user-management/admin',
    TENANT_DELETION,
    { token, epoch: epoch ?? null },
    { identity: true },
  );
  return data.tenantDeletion ?? null;
}

/**
 * Lists one page of deletion records, newest cut first, optionally filtered by completion.
 *
 * The page size is not advisory — the server clamps it and reports `pagination.totalRecords`,
 * which is what lets this page know whether it is truncating. It previously asked for 50 and
 * could never learn there was a 51st, so the history showed its first page and said nothing;
 * worse, an omitted limit reached the server as "every record ever written".
 */
export async function listTenantDeletions(
  criteria: TenantDeletionSearchCriteria,
): Promise<TenantDeletionSearchResults> {
  const data = await gql(
    'user-management/admin',
    TENANT_DELETIONS,
    { criteria },
    { identity: true },
  );
  return data.tenantDeletions;
}

// The deployed functional areas, over the IDENTITY session. The tenant-plane twin
// is listFunctionalAreas in user-management.ts; both exist because the identity
// token has no refresh and is dropped once expired, while the tenant session
// persists — and an operator browsing a tenant they are not a member of may hold
// no tenant session at all. See lib/capabilities.tsx.

const ADMIN_FUNCTIONAL_AREAS = graphql(`
  query AdminFunctionalAreas {
    functionalAreas
  }
`);

export async function listAdminFunctionalAreas(): Promise<string[]> {
  const data = await gql('user-management/admin', ADMIN_FUNCTIONAL_AREAS);
  return data.functionalAreas;
}
