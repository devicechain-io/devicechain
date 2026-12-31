/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/**
 * Filters and paging for searching the audit journal. Every filter is optional and filters
 * are combined with AND.
 */
export type AdminAuditEventSearchCriteria = {
  /** Only entries whose actor contains this text. The match ignores case. At most 256 bytes; longer input is refused with LIMIT_EXCEEDED. */
  actor?: string | null | undefined;
  /** Only entries of this category, `auth` or `mutation`. Exact match. */
  category?: string | null | undefined;
  /** Only entries at or before this time, as an RFC 3339 timestamp. */
  endTime?: string | null | undefined;
  /** Only entries of this operation, such as `login` or `update`. Exact match. */
  operation?: string | null | undefined;
  /** Page to return, starting at 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
  /** Only entries at or after this time, as an RFC 3339 timestamp. */
  startTime?: string | null | undefined;
  /**
   * Only entries belonging to the tenant with this token. Exact match. Entries that belong
   * to no tenant are excluded when this is set. A deleted tenant's entries are kept under
   * its deletion's `retainedAuditTenant`, not under its token.
   */
  tenant?: string | null | undefined;
};

/** Fields for a new identity. */
export type AdminIdentityCreateRequest = {
  /** The identity's email address. It becomes the sign-in name, is stored lower-cased and cannot be changed. It must not already be in use. */
  email: string;
  /** Whether the identity may sign in. Send false to create it disabled. */
  enabled: boolean;
  /** Given name, shown in the console. A blank value is stored as unset. */
  firstName?: string | null | undefined;
  /** Family name, shown in the console. A blank value is stored as unset. */
  lastName?: string | null | undefined;
  /** The initial password. It must not be empty. It is stored hashed and cannot be read back. */
  password: string;
  /** Tokens of the system roles to assign. Each must name an existing role with system scope; an empty list assigns none. */
  systemRoles: Array<string>;
};

/** Fields for a new role. */
export type AdminRoleCreateRequest = {
  /**
   * The authorities to grant, as listed by the authorities query for the same scope; `*` is
   * allowed at either scope. An unknown authority, or one that belongs to the other scope,
   * rejects the request. An empty list creates a role that grants nothing.
   */
  authorities: Array<string>;
  /** Free-text description. */
  description?: string | null | undefined;
  /** Human-readable name. */
  name?: string | null | undefined;
  /** `system` or `tenant`. A role's scope cannot be changed afterwards. */
  scope: string;
  /** Identifier for the role, unique within its scope. */
  token: string;
};

/**
 * A partial update to a role. Omit a field to keep it, send a value to set it, or send null
 * to clear it. The role is named by the mutation's scope and token arguments, which cannot
 * be changed.
 */
export type AdminRoleUpdateRequest = {
  /**
   * The complete new set of authorities, replacing the current set. Null and an empty list
   * both leave the role granting nothing. Validated as for creation; an unknown authority,
   * or one that belongs to the other scope, rejects the whole update.
   */
  authorities?: Array<string> | null | undefined;
  /** New description, or null to clear it. */
  description?: string | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
};

/** Fields for a new tenant. */
export type AdminTenantCreateRequest = {
  /**
   * Records the tenant's agreement to have its data sent to an external AI model provider.
   * Omit it for not agreed.
   */
  aiExternalEnabled?: boolean | null | undefined;
  /** Override of the AI inference burst allowance, in requests. Must be positive. Omit to inherit. */
  aiInferenceBurst?: number | null | undefined;
  /** Override of the sustained AI inference rate in requests per minute. Must be positive. Omit to inherit. */
  aiInferenceRequestsPerMinute?: number | null | undefined;
  /** Free-form settings as a JSON object serialized to a string. Omit it, or send an empty string or `{}`, for none. */
  config?: string | null | undefined;
  /**
   * Override of the most geofences the tenant may have. A positive whole number of at most
   * 4000; a larger value is rejected, not clamped. Omit to inherit.
   */
  geoFenceCeiling?: number | null | undefined;
  /**
   * Override of the most positions the tenant's geofences may have in total. A positive whole
   * number of at most 128000; a larger value is rejected, not clamped. Omit to inherit.
   */
  geoFencePositionBudget?: number | null | undefined;
  /**
   * Override of the most positions one geofence may have, across all of its rings. A
   * positive whole number of at most 1024; a larger value is rejected, not clamped. Omit to
   * inherit.
   */
  geoFencePositionCeiling?: number | null | undefined;
  /**
   * Override of how many commands may be held waiting for offline devices. Any positive
   * whole number. Omit to inherit the tier's value, then the command service's default.
   */
  heldCommandCeiling?: number | null | undefined;
  /** Override of the ingest burst allowance, in readings. Must be positive. Omit to inherit. */
  ingestBurst?: number | null | undefined;
  /**
   * Ingest ceiling override, in readings (decoded samples) per second. Must be positive;
   * omit it to inherit the tier's ceiling, then the platform default.
   */
  ingestReadingsPerSecond?: number | null | undefined;
  /** Human-readable name. */
  name?: string | null | undefined;
  /** Override of the outbound burst allowance, in calls. Must be positive. Omit to inherit. */
  outboundBurst?: number | null | undefined;
  /**
   * Outbound ceiling override, in connector calls dispatched per second. Must be positive;
   * omit it to inherit the tier's ceiling, then the platform default.
   */
  outboundCallsPerSecond?: number | null | undefined;
  /** Override of the self-registration burst allowance, in registrations. Must be positive. Omit to inherit. */
  provisioningBurst?: number | null | undefined;
  /**
   * Override of the sustained device self-registration rate, in registrations per second.
   * Must be positive. Omit to inherit the tier's value, then the platform default.
   */
  provisioningRegistrationsPerSecond?: number | null | undefined;
  /**
   * Override of the overload-protection priority: a whole number from 1 to 100, higher
   * meaning the tenant's traffic is refused later when the platform is overloaded; 80 to 100
   * is never refused. Omit to inherit the tier's value, then the platform default.
   */
  shedPriority?: number | null | undefined;
  /** Token of the tier to package the tenant at. The tier must exist. */
  tierToken: string;
  /**
   * Unique identifier for the tenant: letters, digits, hyphens and underscores, starting
   * with a letter or digit, at most 128 characters. It cannot be changed. Choose a token
   * never used on this instance, even with different capitalization. Omit it or send null
   * to generate a UUIDv4. A generated token offers no retry guarantee. Callers that may
   * retry should supply their own UUID.
   */
  token?: string | null | undefined;
};

/** Fields for a new tenant tier. */
export type AdminTenantTierCreateRequest = {
  /**
   * A color name from tierColorPalette. Omit it, or send null or an empty string, for no
   * color; an unknown name rejects the request.
   */
  color?: string | null | undefined;
  /**
   * The tier's settings as a JSON object serialized to a string, using the keys described
   * on AdminTenantTier.config. An unknown key, or a value outside its allowed range, rejects
   * the request. Omit it, or send an empty string or `{}`, for a tier with no settings.
   */
  config?: string | null | undefined;
  /** Free-text description. */
  description?: string | null | undefined;
  /** Human-readable name. */
  name?: string | null | undefined;
  /**
   * Unique identifier for the tier: letters, digits, hyphens and underscores, starting with
   * a letter or digit, at most 128 characters.
   */
  token: string;
};

/**
 * A partial update to a tier. Omit a field to keep it, send a value to set it, or send null
 * to clear it. The tier is named by the mutation's token argument. Changes apply to every
 * tenant at the tier.
 */
export type AdminTenantTierUpdateRequest = {
  /**
   * A color name from tierColorPalette, trimmed of surrounding spaces. Null or an empty
   * string clears it; an unknown name rejects the request.
   */
  color?: string | null | undefined;
  /**
   * The tier's settings as a JSON object serialized to a string, replacing the current
   * settings entirely. Null, an empty string or `{}` removes all of them, so every tenant at
   * the tier then falls back to the platform defaults. An unknown key, or a value outside
   * its allowed range, rejects the request.
   */
  config?: string | null | undefined;
  /** New description, or null to clear it. */
  description?: string | null | undefined;
  /** Revision read by the editor. A changed or replaced record fails with CONFLICT. Omit to update unconditionally. */
  expectedRevision?: string | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
};

/**
 * A partial update to a tenant. For every field, omitting it keeps the stored value, sending
 * a value sets it, and sending null clears it. Clearing a limit removes the tenant's own
 * override, so the tier's value applies, then the platform default; it never makes the tenant
 * unlimited. The tenant is named by the mutation's token argument. Limits are validated as
 * for creation.
 */
export type AdminTenantUpdateRequest = {
  /**
   * Whether the tenant has agreed to have its data sent to an external AI model provider.
   * Null clears the record, which counts as not agreed.
   */
  aiExternalEnabled?: boolean | null | undefined;
  /** Override of the AI inference burst allowance, in requests. Must be positive. */
  aiInferenceBurst?: number | null | undefined;
  /** Override of the sustained AI inference rate, in requests per minute. Must be positive. */
  aiInferenceRequestsPerMinute?: number | null | undefined;
  /**
   * Free-form settings as a JSON object serialized to a string, replacing the current ones.
   * Null, an empty string or `{}` clears them.
   */
  config?: string | null | undefined;
  /** Revision read by the editor. A changed or replaced record fails with CONFLICT. Omit to update unconditionally. */
  expectedRevision?: string | null | undefined;
  /** Override of the most geofences the tenant may have. A positive whole number of at most 4000. */
  geoFenceCeiling?: number | null | undefined;
  /** Override of the most positions the tenant's geofences may have in total. A positive whole number of at most 128000. */
  geoFencePositionBudget?: number | null | undefined;
  /** Override of the most positions one geofence may have. A positive whole number of at most 1024. */
  geoFencePositionCeiling?: number | null | undefined;
  /** Override of how many commands may be held waiting for offline devices. A positive whole number. */
  heldCommandCeiling?: number | null | undefined;
  /** Override of the ingest burst allowance, in readings. Must be positive. Omitted leaves it as it is; null removes it so the tenant inherits. */
  ingestBurst?: number | null | undefined;
  /**
   * Ingest ceiling override, in readings (decoded samples) per second. Omitted leaves it
   * as it is; null removes it so the tenant inherits; a value must be positive.
   */
  ingestReadingsPerSecond?: number | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
  /** Override of the outbound burst allowance, in calls. Must be positive. Omitted leaves it as it is; null removes it so the tenant inherits. */
  outboundBurst?: number | null | undefined;
  /**
   * Outbound ceiling override, in connector calls dispatched per second. Omitted leaves it
   * as it is; null removes it so the tenant inherits; a value must be positive.
   */
  outboundCallsPerSecond?: number | null | undefined;
  /** Override of the self-registration burst allowance, in registrations. Must be positive. Omitted leaves it as it is; null removes it so the tenant inherits. */
  provisioningBurst?: number | null | undefined;
  /**
   * Override of the sustained device self-registration rate, in registrations per second.
   * Must be positive. Omitted leaves it as it is; null removes it so the tenant inherits.
   */
  provisioningRegistrationsPerSecond?: number | null | undefined;
  /** Override of the overload-protection priority, a whole number from 1 to 100. */
  shedPriority?: number | null | undefined;
  /**
   * Token of the tier to move the tenant to; the change takes effect within about a minute.
   * Omit it to keep the current tier. Null is rejected, because every tenant has a tier.
   */
  tierToken?: string | null | undefined;
};

/** What a tenant deletion is currently waiting on. */
export type DeletionWait =
  /** Nothing is outstanding. */
  | 'NONE'
  /** Every storage system is clean but has not yet stayed clean for the required settling period. */
  | 'SETTLE'
  /**
   * At least one storage system has not reported clean. This is the only wait that needs a
   * person; blockedBy says which system and why.
   */
  | 'STORES'
  /** The stores are clean and settled. The coordinator is waiting for old device credentials to expire. */
  | 'TOKEN_HOLD';

/** A claim requirement to set on a connection. */
export type IdpClaimRequirementInput = {
  /** Claim name, for example `hd` or `tid`. */
  name: string;
  /** Required value. */
  value: string;
};

/** Data to create a connection. */
export type IdpConnectionCreateRequest = {
  /**
   * PEM text of private CA certificates to trust, besides the system's roots, for this provider's
   * TLS certificate (an on-premises provider whose certificate a private CA signed). Up to 64 KiB
   * of CERTIFICATE blocks; a private key is refused. The provider's discovery document must be
   * reachable under it.
   */
  caBundle?: string | null | undefined;
  /** The client identifier registered at the provider. */
  clientId: string;
  /** The client secret. Write-only; leave out for a public client. */
  clientSecret?: string | null | undefined;
  /** Name of the claim carrying the email address; defaults to `email`. */
  emailClaim?: string | null | undefined;
  /** Name of the claim carrying group values; defaults to `groups`. */
  groupsClaim?: string | null | undefined;
  /** The provider's issuer, an https address. A shared multi-tenant issuer must be pinned to your organisation by a required claim. */
  issuer: string;
  /** `tenant` or `instance`. */
  kind: string;
  /**
   * For an instance connection with no required authentication methods: your statement that the
   * provider enforces multi-factor sign-in. It is recorded in the audit journal.
   */
  mfaEnforcedByIdp?: boolean | null | undefined;
  /** Display name. */
  name: string;
  /** Authentication methods of which a sign-in must report at least one. */
  requiredAmr?: Array<string> | null | undefined;
  /** Claims every sign-in must carry with exactly these values (Google needs `hd`, Microsoft needs `tid`). */
  requiredClaims?: Array<IdpClaimRequirementInput> | null | undefined;
  /** OAuth scopes to request; defaults to openid, email and profile. */
  scopes?: Array<string> | null | undefined;
  /** Short unique token for the connection (letters, digits and hyphens). */
  token: string;
};

/**
 * Changes to a connection. A partial update: leaving a field out keeps its stored value. The
 * issuer, kind and token cannot be changed.
 */
export type IdpConnectionUpdateRequest = {
  /** New client identifier. */
  clientId?: string | null | undefined;
  /** New email claim name. */
  emailClaim?: string | null | undefined;
  /** True to accept sign-ins through the connection; enabling needs approved discovery. */
  enabled?: boolean | null | undefined;
  /** New groups claim name. */
  groupsClaim?: string | null | undefined;
  /** New display name. */
  name?: string | null | undefined;
  /** True to sign people out at the provider too when they sign out; see IdpConnection.providerSignOut. */
  providerSignOut?: boolean | null | undefined;
  /** The complete new list of required authentication methods. */
  requiredAmr?: Array<string> | null | undefined;
  /** The complete new list of scopes. */
  scopes?: Array<string> | null | undefined;
};

/** One group-to-role mapping to set. */
export type IdpRoleMappingInput = {
  /** The group value in the provider's groups claim. */
  group: string;
  /** Token of a tenant role. System roles are refused. */
  role: string;
};

/** (Preview: may change in a minor release.) Data to create a SAML connection. */
export type SamlConnectionCreateRequest = {
  /** (Preview: may change in a minor release.) The provider's SAML 2.0 metadata document, as XML text of up to 256 KiB describing one identity provider. */
  metadata: string;
  /** (Preview: may change in a minor release.) Display name. */
  name: string;
  /** (Preview: may change in a minor release.) Token of the one tenant the connection serves. It cannot be changed later. */
  tenant: string;
  /** (Preview: may change in a minor release.) Short unique token for the connection (letters, digits and hyphens). */
  token: string;
};

/** Paging and an optional completion filter for listing tenant deletions. */
export type TenantDeletionSearchCriteria = {
  /** True for deletions that have finished, false for those still in progress. Omit it for both. */
  completed?: boolean | null | undefined;
  /** Page to return, starting at 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

export type IdentitiesQueryVariables = Exact<{ [key: string]: never; }>;


export type IdentitiesQuery = { identities: Array<{ id: string, email: string, firstName: string | null, lastName: string | null, enabled: boolean, systemRoles: Array<string>, mfaEnabled: boolean, createdAt: string | null, updatedAt: string | null, memberships: Array<{ tenant: string, enabled: boolean, roles: Array<string> }> }> };

export type AdminTenantListFieldsFragment = { id: string, token: string, name: string | null, enabled: boolean, purgeState: string, purgeEpoch: string | null, ssoEnforced: boolean, mfaRequired: boolean, mfaRequiredByTier: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null }, effectiveSettings: Array<{ dimension: { name: string, label: string, rateUnit: string }, rate: { source: string, value: number | null, tier: number | null, override: number | null }, burst: { source: string, value: number | null, tier: number | null, override: number | null } }>, effectiveScalarSettings: Array<{ key: string, label: string, source: string, value: number | null, tier: number | null, override: number | null }> };

export type TenantsQueryVariables = Exact<{ [key: string]: never; }>;


export type TenantsQuery = { tenants: Array<{ revision: string, id: string, token: string, name: string | null, enabled: boolean, purgeState: string, purgeEpoch: string | null, ssoEnforced: boolean, mfaRequired: boolean, mfaRequiredByTier: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null }, effectiveSettings: Array<{ dimension: { name: string, label: string, rateUnit: string }, rate: { source: string, value: number | null, tier: number | null, override: number | null }, burst: { source: string, value: number | null, tier: number | null, override: number | null } }>, effectiveScalarSettings: Array<{ key: string, label: string, source: string, value: number | null, tier: number | null, override: number | null }> }> };

export type TenantsWithoutRevisionQueryVariables = Exact<{ [key: string]: never; }>;


export type TenantsWithoutRevisionQuery = { tenants: Array<{ id: string, token: string, name: string | null, enabled: boolean, purgeState: string, purgeEpoch: string | null, ssoEnforced: boolean, mfaRequired: boolean, mfaRequiredByTier: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null }, effectiveSettings: Array<{ dimension: { name: string, label: string, rateUnit: string }, rate: { source: string, value: number | null, tier: number | null, override: number | null }, burst: { source: string, value: number | null, tier: number | null, override: number | null } }>, effectiveScalarSettings: Array<{ key: string, label: string, source: string, value: number | null, tier: number | null, override: number | null }> }> };

export type GovernanceDimensionsQueryVariables = Exact<{ [key: string]: never; }>;


export type GovernanceDimensionsQuery = { governanceDimensions: Array<{ name: string, label: string, rateField: string, burstField: string, rateUnit: string }> };

export type TenantTiersQueryVariables = Exact<{ [key: string]: never; }>;


export type TenantTiersQuery = { tenantTiers: Array<{ id: string, token: string, name: string | null, description: string | null, color: string | null, displayOrder: number }> };

export type AdminTenantTierDetailFieldsFragment = { id: string, token: string, name: string | null, description: string | null, config: string | null, color: string | null, displayOrder: number, tenantCount: number, createdAt: string | null, updatedAt: string | null };

export type TenantTierCatalogQueryVariables = Exact<{ [key: string]: never; }>;


export type TenantTierCatalogQuery = { tenantTiers: Array<{ revision: string, id: string, token: string, name: string | null, description: string | null, config: string | null, color: string | null, displayOrder: number, tenantCount: number, createdAt: string | null, updatedAt: string | null }> };

export type TenantTierCatalogWithoutRevisionQueryVariables = Exact<{ [key: string]: never; }>;


export type TenantTierCatalogWithoutRevisionQuery = { tenantTiers: Array<{ id: string, token: string, name: string | null, description: string | null, config: string | null, color: string | null, displayOrder: number, tenantCount: number, createdAt: string | null, updatedAt: string | null }> };

export type CreateTenantTierMutationVariables = Exact<{
  request: AdminTenantTierCreateRequest;
}>;


export type CreateTenantTierMutation = { createTenantTier: { revision: string, id: string, token: string, name: string | null, description: string | null, config: string | null, color: string | null, displayOrder: number, tenantCount: number, createdAt: string | null, updatedAt: string | null } };

export type CreateTenantTierWithoutRevisionMutationVariables = Exact<{
  request: AdminTenantTierCreateRequest;
}>;


export type CreateTenantTierWithoutRevisionMutation = { createTenantTier: { id: string, token: string, name: string | null, description: string | null, config: string | null, color: string | null, displayOrder: number, tenantCount: number, createdAt: string | null, updatedAt: string | null } };

export type UpdateTenantTierMutationVariables = Exact<{
  token: string;
  request: AdminTenantTierUpdateRequest;
}>;


export type UpdateTenantTierMutation = { updateTenantTier: { revision: string, id: string, token: string, name: string | null, description: string | null, config: string | null, color: string | null, displayOrder: number, tenantCount: number, createdAt: string | null, updatedAt: string | null } };

export type UpdateTenantTierWithoutRevisionMutationVariables = Exact<{
  token: string;
  request: AdminTenantTierUpdateRequest;
}>;


export type UpdateTenantTierWithoutRevisionMutation = { updateTenantTier: { id: string, token: string, name: string | null, description: string | null, config: string | null, color: string | null, displayOrder: number, tenantCount: number, createdAt: string | null, updatedAt: string | null } };

export type DeleteTenantTierMutationVariables = Exact<{
  token: string;
}>;


export type DeleteTenantTierMutation = { deleteTenantTier: boolean };

export type TierColorPaletteQueryVariables = Exact<{ [key: string]: never; }>;


export type TierColorPaletteQuery = { tierColorPalette: { colors: Array<string> } };

export type ReorderTenantTiersMutationVariables = Exact<{
  orderedTokens: Array<string> | string;
  expectedOrder: Array<string> | string;
}>;


export type ReorderTenantTiersMutation = { reorderTenantTiers: Array<{ id: string, token: string, displayOrder: number }> };

export type ReorderTenantTiersWithoutExpectedOrderMutationVariables = Exact<{
  orderedTokens: Array<string> | string;
}>;


export type ReorderTenantTiersWithoutExpectedOrderMutation = { reorderTenantTiers: Array<{ id: string, token: string, displayOrder: number }> };

export type RolesQueryVariables = Exact<{
  scope?: string | null | undefined;
}>;


export type RolesQuery = { roles: Array<{ id: string, scope: string, token: string, name: string | null, description: string | null, authorities: Array<string>, createdAt: string | null, updatedAt: string | null }> };

export type AdminAuditEventsQueryVariables = Exact<{
  criteria: AdminAuditEventSearchCriteria;
}>;


export type AdminAuditEventsQuery = { auditEvents: { results: Array<{ id: string, occurredTime: string, category: string, tenant: string | null, actor: string, operation: string, tableName: string | null, entityPk: string | null, entityLabel: string | null, rowsAffected: number }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AuthoritiesQueryVariables = Exact<{
  scope?: string | null | undefined;
}>;


export type AuthoritiesQuery = { authorities: Array<string> };

export type CreateIdentityMutationVariables = Exact<{
  request: AdminIdentityCreateRequest;
}>;


export type CreateIdentityMutation = { createIdentity: { id: string, email: string, firstName: string | null, lastName: string | null, enabled: boolean, systemRoles: Array<string>, mfaEnabled: boolean, createdAt: string | null, updatedAt: string | null, memberships: Array<{ tenant: string, enabled: boolean, roles: Array<string> }> } };

export type SetIdentityEnabledMutationVariables = Exact<{
  email: string;
  enabled: boolean;
}>;


export type SetIdentityEnabledMutation = { setIdentityEnabled: { id: string, email: string, firstName: string | null, lastName: string | null, enabled: boolean, systemRoles: Array<string>, mfaEnabled: boolean, createdAt: string | null, updatedAt: string | null, memberships: Array<{ tenant: string, enabled: boolean, roles: Array<string> }> } };

export type SetSystemRolesMutationVariables = Exact<{
  email: string;
  roleTokens: Array<string> | string;
}>;


export type SetSystemRolesMutation = { setSystemRoles: { id: string, email: string, firstName: string | null, lastName: string | null, enabled: boolean, systemRoles: Array<string>, mfaEnabled: boolean, createdAt: string | null, updatedAt: string | null, memberships: Array<{ tenant: string, enabled: boolean, roles: Array<string> }> } };

export type SetPasswordMutationVariables = Exact<{
  email: string;
  password: string;
}>;


export type SetPasswordMutation = { setPassword: { id: string, email: string, enabled: boolean } };

export type DeleteIdentityMutationVariables = Exact<{
  email: string;
}>;


export type DeleteIdentityMutation = { deleteIdentity: boolean };

export type AddMembershipMutationVariables = Exact<{
  email: string;
  tenant: string;
  roleTokens: Array<string> | string;
}>;


export type AddMembershipMutation = { addMembership: { id: string, email: string, memberships: Array<{ tenant: string, enabled: boolean, roles: Array<string> }> } };

export type SetMembershipRolesMutationVariables = Exact<{
  email: string;
  tenant: string;
  roleTokens: Array<string> | string;
}>;


export type SetMembershipRolesMutation = { setMembershipRoles: { id: string, email: string, memberships: Array<{ tenant: string, enabled: boolean, roles: Array<string> }> } };

export type SetMembershipEnabledMutationVariables = Exact<{
  email: string;
  tenant: string;
  enabled: boolean;
}>;


export type SetMembershipEnabledMutation = { setMembershipEnabled: { id: string, email: string, memberships: Array<{ tenant: string, enabled: boolean, roles: Array<string> }> } };

export type RemoveMembershipMutationVariables = Exact<{
  email: string;
  tenant: string;
}>;


export type RemoveMembershipMutation = { removeMembership: { id: string, email: string, memberships: Array<{ tenant: string, enabled: boolean, roles: Array<string> }> } };

export type CreateRoleMutationVariables = Exact<{
  request: AdminRoleCreateRequest;
}>;


export type CreateRoleMutation = { createRole: { id: string, scope: string, token: string, name: string | null, description: string | null, authorities: Array<string>, createdAt: string | null, updatedAt: string | null } };

export type UpdateRoleMutationVariables = Exact<{
  scope: string;
  token: string;
  request: AdminRoleUpdateRequest;
}>;


export type UpdateRoleMutation = { updateRole: { id: string, scope: string, token: string, name: string | null, description: string | null, authorities: Array<string>, createdAt: string | null, updatedAt: string | null } };

export type DeleteRoleMutationVariables = Exact<{
  scope: string;
  token: string;
}>;


export type DeleteRoleMutation = { deleteRole: boolean };

export type AdminTenantRecordFieldsFragment = { id: string, token: string, name: string | null, enabled: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null } };

export type CreateTenantMutationVariables = Exact<{
  request: AdminTenantCreateRequest;
}>;


export type CreateTenantMutation = { createTenant: { revision: string, id: string, token: string, name: string | null, enabled: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null } } };

export type CreateTenantWithoutRevisionMutationVariables = Exact<{
  request: AdminTenantCreateRequest;
}>;


export type CreateTenantWithoutRevisionMutation = { createTenant: { id: string, token: string, name: string | null, enabled: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null } } };

export type UpdateTenantMutationVariables = Exact<{
  token: string;
  request: AdminTenantUpdateRequest;
}>;


export type UpdateTenantMutation = { updateTenant: { revision: string, id: string, token: string, name: string | null, enabled: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null } } };

export type UpdateTenantWithoutRevisionMutationVariables = Exact<{
  token: string;
  request: AdminTenantUpdateRequest;
}>;


export type UpdateTenantWithoutRevisionMutation = { updateTenant: { id: string, token: string, name: string | null, enabled: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null } } };

export type SetTenantEnabledMutationVariables = Exact<{
  token: string;
  enabled: boolean;
}>;


export type SetTenantEnabledMutation = { setTenantEnabled: { revision: string, id: string, token: string, name: string | null, enabled: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null } } };

export type SetTenantEnabledWithoutRevisionMutationVariables = Exact<{
  token: string;
  enabled: boolean;
}>;


export type SetTenantEnabledWithoutRevisionMutation = { setTenantEnabled: { id: string, token: string, name: string | null, enabled: boolean, config: string | null, ingestReadingsPerSecond: number | null, ingestBurst: number | null, outboundCallsPerSecond: number | null, outboundBurst: number | null, aiExternalEnabled: boolean | null, aiInferenceRequestsPerMinute: number | null, aiInferenceBurst: number | null, provisioningRegistrationsPerSecond: number | null, provisioningBurst: number | null, heldCommandCeiling: number | null, shedPriority: number | null, geoFencePositionCeiling: number | null, geoFenceCeiling: number | null, geoFencePositionBudget: number | null, createdAt: string | null, updatedAt: string | null, tier: { token: string, name: string | null, color: string | null } } };

export type SetTenantSsoEnforcedMutationVariables = Exact<{
  tenant: string;
  enforced: boolean;
}>;


export type SetTenantSsoEnforcedMutation = { setTenantSsoEnforced: { token: string, ssoEnforced: boolean } };

export type SetTenantMfaRequiredMutationVariables = Exact<{
  tenant: string;
  required: boolean;
}>;


export type SetTenantMfaRequiredMutation = { setTenantMfaRequired: { token: string, mfaRequired: boolean, mfaRequiredByTier: boolean } };

export type ResetIdentityMfaMutationVariables = Exact<{
  email: string;
  newPassword?: string | null | undefined;
}>;


export type ResetIdentityMfaMutation = { resetIdentityMfa: { id: string, email: string, mfaEnabled: boolean } };

export type DeleteTenantMutationVariables = Exact<{
  token: string;
}>;


export type DeleteTenantMutation = { deleteTenant: boolean };

export type TenantDeletionQueryVariables = Exact<{
  token: string;
  epoch?: string | null | undefined;
}>;


export type TenantDeletionQuery = { tenantDeletion: { token: string, epoch: string, completedAt: string | null, rowsErased: number, awaiting: DeletionWait, elapsesAt: string | null, blockedBy: Array<string>, stores: Array<{ store: string, complete: boolean, rowsErased: number, retaining: string | null, lastError: string | null, note: string | null, attemptedAt: string | null, cleanSince: string | null }> } | null };

export type TenantDeletionsQueryVariables = Exact<{
  criteria: TenantDeletionSearchCriteria;
}>;


export type TenantDeletionsQuery = { tenantDeletions: { results: Array<{ token: string, epoch: string, retainedAuditTenant: string, completedAt: string | null, rowsErased: number, awaiting: DeletionWait, elapsesAt: string | null, blockedBy: Array<string>, stores: Array<{ store: string, complete: boolean, rowsErased: number, retaining: string | null, lastError: string | null, note: string | null, attemptedAt: string | null, cleanSince: string | null }> }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AdminFunctionalAreasQueryVariables = Exact<{ [key: string]: never; }>;


export type AdminFunctionalAreasQuery = { functionalAreas: Array<string> };

export type IdpConnectionsQueryVariables = Exact<{ [key: string]: never; }>;


export type IdpConnectionsQuery = { idpConnections: Array<{ token: string, name: string, kind: string, enabled: boolean, issuer: string, hasSecret: boolean, tenants: Array<string>, domains: Array<{ domain: string }>, discovery: { approved: boolean, fingerprint: string } }> };

export type IdpConnectionQueryVariables = Exact<{
  token: string;
}>;


export type IdpConnectionQuery = { idpConnection: { token: string, name: string, kind: string, enabled: boolean, issuer: string, clientId: string, hasSecret: boolean, scopes: Array<string>, emailClaim: string, requiredAmr: Array<string>, tenants: Array<string>, callbackUrl: string, providerSignOut: boolean, signOutReturnUrls: Array<string>, createdAt: string | null, updatedAt: string | null, requiredClaims: Array<{ name: string, value: string }>, domains: Array<{ domain: string, verifiedAt: string, verifiedBy: string }>, caCertificates: Array<{ fingerprintSha256: string, subject: string, issuer: string, notBefore: string, notAfter: string, isCa: boolean }>, discovery: { authorizationEndpoint: string, tokenEndpoint: string, jwksUri: string, endSessionEndpoint: string | null, fetchedAt: string | null, fingerprint: string, approved: boolean, approvedBy: string | null, approvedAt: string | null } } | null };

export type SsoLinkRequestsQueryVariables = Exact<{ [key: string]: never; }>;


export type SsoLinkRequestsQuery = { ssoLinkRequests: Array<{ id: string, connection: string, subject: string, email: string, createdAt: string | null, identityExists: boolean, subjectChanged: boolean, manualMemberships: Array<string> }> };

export type CreateIdpConnectionMutationVariables = Exact<{
  request: IdpConnectionCreateRequest;
}>;


export type CreateIdpConnectionMutation = { createIdpConnection: { token: string } };

export type UpdateIdpConnectionMutationVariables = Exact<{
  token: string;
  request: IdpConnectionUpdateRequest;
}>;


export type UpdateIdpConnectionMutation = { updateIdpConnection: { token: string } };

export type SetIdpRequiredClaimsMutationVariables = Exact<{
  token: string;
  claims: Array<IdpClaimRequirementInput> | IdpClaimRequirementInput;
}>;


export type SetIdpRequiredClaimsMutation = { setIdpRequiredClaims: { token: string } };

export type DeleteIdpConnectionMutationVariables = Exact<{
  token: string;
}>;


export type DeleteIdpConnectionMutation = { deleteIdpConnection: boolean };

export type SetIdpConnectionSecretMutationVariables = Exact<{
  token: string;
  secret: string;
}>;


export type SetIdpConnectionSecretMutation = { setIdpConnectionSecret: { token: string } };

export type SetIdpCaBundleMutationVariables = Exact<{
  token: string;
  caBundle: string;
}>;


export type SetIdpCaBundleMutation = { setIdpCaBundle: { token: string } };

export type SetIdpConnectionTenantsMutationVariables = Exact<{
  token: string;
  tenants: Array<string> | string;
}>;


export type SetIdpConnectionTenantsMutation = { setIdpConnectionTenants: { token: string } };

export type AddIdpDomainMutationVariables = Exact<{
  token: string;
  domain: string;
}>;


export type AddIdpDomainMutation = { addIdpDomain: { token: string } };

export type RemoveIdpDomainMutationVariables = Exact<{
  token: string;
  domain: string;
}>;


export type RemoveIdpDomainMutation = { removeIdpDomain: { token: string } };

export type RefreshIdpDiscoveryMutationVariables = Exact<{
  token: string;
}>;


export type RefreshIdpDiscoveryMutation = { refreshIdpDiscovery: { token: string } };

export type ApproveIdpDiscoveryMutationVariables = Exact<{
  token: string;
  fingerprint: string;
}>;


export type ApproveIdpDiscoveryMutation = { approveIdpDiscovery: { token: string } };

export type ApproveSsoLinkRequestMutationVariables = Exact<{
  id: string | number;
  membershipDisposition?: string | null | undefined;
}>;


export type ApproveSsoLinkRequestMutation = { approveSsoLinkRequest: boolean };

export type RejectSsoLinkRequestMutationVariables = Exact<{
  id: string | number;
}>;


export type RejectSsoLinkRequestMutation = { rejectSsoLinkRequest: boolean };

export type SsoPreviewsQueryVariables = Exact<{ [key: string]: never; }>;


export type SsoPreviewsQuery = { ssoPreviews: { saml: boolean, scim: boolean } };

export type SamlConnectionsQueryVariables = Exact<{ [key: string]: never; }>;


export type SamlConnectionsQuery = { samlConnections: Array<{ token: string, name: string, tenant: string | null, entityId: string, enabled: boolean, domains: Array<{ domain: string }> }> };

export type SamlConnectionQueryVariables = Exact<{
  token: string;
}>;


export type SamlConnectionQuery = { samlConnection: { token: string, name: string, tenant: string | null, entityId: string, ssoUrl: string | null, ssoUrlApprovedBy: string | null, ssoUrlApprovedAt: string | null, pendingSsoUrl: string | null, trustRevision: number, enabled: boolean, authnContexts: Array<string>, domains: Array<{ domain: string, verifiedAt: string, verifiedBy: string }>, certificates: Array<{ fingerprintSha256: string, subject: string, notBefore: string, notAfter: string, state: string, trusted: boolean, stagedBy: string, stagedAt: string | null, confirmedBy: string | null, confirmedAt: string | null, retiredBy: string | null, retiredAt: string | null }> } | null };

export type SamlServiceProviderQueryVariables = Exact<{
  token: string;
}>;


export type SamlServiceProviderQuery = { samlServiceProvider: { entityId: string, acsUrl: string, metadata: string } | null };

export type CreateSamlConnectionMutationVariables = Exact<{
  request: SamlConnectionCreateRequest;
}>;


export type CreateSamlConnectionMutation = { createSamlConnection: { token: string } };

export type ImportSamlMetadataMutationVariables = Exact<{
  token: string;
  metadata: string;
}>;


export type ImportSamlMetadataMutation = { importSamlMetadata: { token: string } };

export type ApproveSamlEndpointMutationVariables = Exact<{
  token: string;
  ssoUrl: string;
  trustRevision: number;
}>;


export type ApproveSamlEndpointMutation = { approveSamlEndpoint: { token: string } };

export type ConfirmSamlCertificateMutationVariables = Exact<{
  token: string;
  fingerprintSha256: string;
  trustRevision: number;
}>;


export type ConfirmSamlCertificateMutation = { confirmSamlCertificate: { token: string } };

export type SetSamlAuthnContextsMutationVariables = Exact<{
  token: string;
  authnContexts: Array<string> | string;
  trustRevision: number;
}>;


export type SetSamlAuthnContextsMutation = { setSamlAuthnContexts: { token: string } };

export type EnableSamlConnectionMutationVariables = Exact<{
  token: string;
  trustRevision: number;
}>;


export type EnableSamlConnectionMutation = { enableSamlConnection: { token: string } };

export type RetireSamlCertificateMutationVariables = Exact<{
  token: string;
  fingerprintSha256: string;
}>;


export type RetireSamlCertificateMutation = { retireSamlCertificate: { token: string } };

export type DisableSamlConnectionMutationVariables = Exact<{
  token: string;
}>;


export type DisableSamlConnectionMutation = { disableSamlConnection: { token: string } };

export type AddSamlDomainMutationVariables = Exact<{
  token: string;
  domain: string;
}>;


export type AddSamlDomainMutation = { addSamlDomain: { token: string } };

export type RemoveSamlDomainMutationVariables = Exact<{
  token: string;
  domain: string;
}>;


export type RemoveSamlDomainMutation = { removeSamlDomain: { token: string } };

export type DeleteSamlConnectionMutationVariables = Exact<{
  token: string;
}>;


export type DeleteSamlConnectionMutation = { deleteSamlConnection: boolean };

export type LinkIdentityMutationVariables = Exact<{
  email: string;
  connection: string;
  subject: string;
}>;


export type LinkIdentityMutation = { linkIdentity: boolean };

export type UnlinkIdentityMutationVariables = Exact<{
  email: string;
  connection: string;
}>;


export type UnlinkIdentityMutation = { unlinkIdentity: boolean };

export type ScimDirectoryQueryVariables = Exact<{
  token: string;
}>;


export type ScimDirectoryQuery = { scimDirectory: { id: string, tenant: string, endpoint: string | null, grantsFromScim: boolean, userCount: number, groupCount: number, createdAt: string | null, tokens: Array<{ id: string, createdAt: string | null, createdBy: string, expiresAt: string | null, revokedAt: string | null }> } | null };

export type CreateScimDirectoryMutationVariables = Exact<{
  token: string;
}>;


export type CreateScimDirectoryMutation = { createScimDirectory: { tenant: string } };

export type IssueScimTokenMutationVariables = Exact<{
  token: string;
  directory: string | number;
  expiresInDays: number;
}>;


export type IssueScimTokenMutation = { issueScimToken: { id: string, value: string } };

export type RevokeScimTokenMutationVariables = Exact<{
  token: string;
  tokenId: string | number;
}>;


export type RevokeScimTokenMutation = { revokeScimToken: boolean };

export type SetScimGrantsMutationVariables = Exact<{
  token: string;
  directory: string | number;
  enabled: boolean;
}>;


export type SetScimGrantsMutation = { setScimGrants: { tenant: string } };

export type DeleteScimDirectoryMutationVariables = Exact<{
  token: string;
  directory: string | number;
  confirm: string;
}>;


export type DeleteScimDirectoryMutation = { deleteScimDirectory: boolean };

export type OidcRoleMappingsQueryVariables = Exact<{
  token: string;
}>;


export type OidcRoleMappingsQuery = { idpConnection: { roleMappings: Array<{ tenant: string, group: string, role: string, fullAuthority: boolean }> } | null };

export type SamlRoleMappingsQueryVariables = Exact<{
  token: string;
}>;


export type SamlRoleMappingsQuery = { samlConnection: { roleMappings: Array<{ tenant: string, group: string, role: string, fullAuthority: boolean }> } | null };

export type SetOidcRoleMappingsMutationVariables = Exact<{
  token: string;
  tenant: string;
  mappings: Array<IdpRoleMappingInput> | IdpRoleMappingInput;
  expectedMappings: Array<IdpRoleMappingInput> | IdpRoleMappingInput;
  acknowledgeFullAuthority?: boolean | null | undefined;
}>;


export type SetOidcRoleMappingsMutation = { setIdpRoleMappings: { token: string } };

export type SetSamlRoleMappingsMutationVariables = Exact<{
  token: string;
  mappings: Array<IdpRoleMappingInput> | IdpRoleMappingInput;
  expectedMappings: Array<IdpRoleMappingInput> | IdpRoleMappingInput;
  acknowledgeFullAuthority?: boolean | null | undefined;
}>;


export type SetSamlRoleMappingsMutation = { setSamlRoleMappings: { token: string } };

export class TypedDocumentString<TResult, TVariables>
  extends String
  implements DocumentTypeDecoration<TResult, TVariables>
{
  __apiType?: NonNullable<DocumentTypeDecoration<TResult, TVariables>['__apiType']>;
  private value: string;
  public __meta__?: Record<string, any> | undefined;

  constructor(value: string, __meta__?: Record<string, any> | undefined) {
    super(value);
    this.value = value;
    this.__meta__ = __meta__;
  }

  override toString(): string & DocumentTypeDecoration<TResult, TVariables> {
    return this.value;
  }
}
export const AdminTenantListFieldsFragmentDoc = new TypedDocumentString(`
    fragment AdminTenantListFields on AdminTenant {
  id
  token
  name
  enabled
  purgeState
  purgeEpoch
  ssoEnforced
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
  heldCommandCeiling
  shedPriority
  geoFencePositionCeiling
  geoFenceCeiling
  geoFencePositionBudget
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
    `, {"fragmentName":"AdminTenantListFields"}) as unknown as TypedDocumentString<AdminTenantListFieldsFragment, unknown>;
export const AdminTenantTierDetailFieldsFragmentDoc = new TypedDocumentString(`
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
    `, {"fragmentName":"AdminTenantTierDetailFields"}) as unknown as TypedDocumentString<AdminTenantTierDetailFieldsFragment, unknown>;
export const AdminTenantRecordFieldsFragmentDoc = new TypedDocumentString(`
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
    `, {"fragmentName":"AdminTenantRecordFields"}) as unknown as TypedDocumentString<AdminTenantRecordFieldsFragment, unknown>;
export const IdentitiesDocument = new TypedDocumentString(`
    query Identities {
  identities {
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
    `) as unknown as TypedDocumentString<IdentitiesQuery, IdentitiesQueryVariables>;
export const TenantsDocument = new TypedDocumentString(`
    query Tenants {
  tenants {
    ...AdminTenantListFields
    revision
  }
}
    fragment AdminTenantListFields on AdminTenant {
  id
  token
  name
  enabled
  purgeState
  purgeEpoch
  ssoEnforced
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
  heldCommandCeiling
  shedPriority
  geoFencePositionCeiling
  geoFenceCeiling
  geoFencePositionBudget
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
}`) as unknown as TypedDocumentString<TenantsQuery, TenantsQueryVariables>;
export const TenantsWithoutRevisionDocument = new TypedDocumentString(`
    query TenantsWithoutRevision {
  tenants {
    ...AdminTenantListFields
  }
}
    fragment AdminTenantListFields on AdminTenant {
  id
  token
  name
  enabled
  purgeState
  purgeEpoch
  ssoEnforced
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
  heldCommandCeiling
  shedPriority
  geoFencePositionCeiling
  geoFenceCeiling
  geoFencePositionBudget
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
}`) as unknown as TypedDocumentString<TenantsWithoutRevisionQuery, TenantsWithoutRevisionQueryVariables>;
export const GovernanceDimensionsDocument = new TypedDocumentString(`
    query GovernanceDimensions {
  governanceDimensions {
    name
    label
    rateField
    burstField
    rateUnit
  }
}
    `) as unknown as TypedDocumentString<GovernanceDimensionsQuery, GovernanceDimensionsQueryVariables>;
export const TenantTiersDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<TenantTiersQuery, TenantTiersQueryVariables>;
export const TenantTierCatalogDocument = new TypedDocumentString(`
    query TenantTierCatalog {
  tenantTiers {
    ...AdminTenantTierDetailFields
    revision
  }
}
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
}`) as unknown as TypedDocumentString<TenantTierCatalogQuery, TenantTierCatalogQueryVariables>;
export const TenantTierCatalogWithoutRevisionDocument = new TypedDocumentString(`
    query TenantTierCatalogWithoutRevision {
  tenantTiers {
    ...AdminTenantTierDetailFields
  }
}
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
}`) as unknown as TypedDocumentString<TenantTierCatalogWithoutRevisionQuery, TenantTierCatalogWithoutRevisionQueryVariables>;
export const CreateTenantTierDocument = new TypedDocumentString(`
    mutation CreateTenantTier($request: AdminTenantTierCreateRequest!) {
  createTenantTier(request: $request) {
    ...AdminTenantTierDetailFields
    revision
  }
}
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
}`) as unknown as TypedDocumentString<CreateTenantTierMutation, CreateTenantTierMutationVariables>;
export const CreateTenantTierWithoutRevisionDocument = new TypedDocumentString(`
    mutation CreateTenantTierWithoutRevision($request: AdminTenantTierCreateRequest!) {
  createTenantTier(request: $request) {
    ...AdminTenantTierDetailFields
  }
}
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
}`) as unknown as TypedDocumentString<CreateTenantTierWithoutRevisionMutation, CreateTenantTierWithoutRevisionMutationVariables>;
export const UpdateTenantTierDocument = new TypedDocumentString(`
    mutation UpdateTenantTier($token: String!, $request: AdminTenantTierUpdateRequest!) {
  updateTenantTier(token: $token, request: $request) {
    ...AdminTenantTierDetailFields
    revision
  }
}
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
}`) as unknown as TypedDocumentString<UpdateTenantTierMutation, UpdateTenantTierMutationVariables>;
export const UpdateTenantTierWithoutRevisionDocument = new TypedDocumentString(`
    mutation UpdateTenantTierWithoutRevision($token: String!, $request: AdminTenantTierUpdateRequest!) {
  updateTenantTier(token: $token, request: $request) {
    ...AdminTenantTierDetailFields
  }
}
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
}`) as unknown as TypedDocumentString<UpdateTenantTierWithoutRevisionMutation, UpdateTenantTierWithoutRevisionMutationVariables>;
export const DeleteTenantTierDocument = new TypedDocumentString(`
    mutation DeleteTenantTier($token: String!) {
  deleteTenantTier(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteTenantTierMutation, DeleteTenantTierMutationVariables>;
export const TierColorPaletteDocument = new TypedDocumentString(`
    query TierColorPalette {
  tierColorPalette {
    colors
  }
}
    `) as unknown as TypedDocumentString<TierColorPaletteQuery, TierColorPaletteQueryVariables>;
export const ReorderTenantTiersDocument = new TypedDocumentString(`
    mutation ReorderTenantTiers($orderedTokens: [String!]!, $expectedOrder: [String!]!) {
  reorderTenantTiers(orderedTokens: $orderedTokens, expectedOrder: $expectedOrder) {
    id
    token
    displayOrder
  }
}
    `) as unknown as TypedDocumentString<ReorderTenantTiersMutation, ReorderTenantTiersMutationVariables>;
export const ReorderTenantTiersWithoutExpectedOrderDocument = new TypedDocumentString(`
    mutation ReorderTenantTiersWithoutExpectedOrder($orderedTokens: [String!]!) {
  reorderTenantTiers(orderedTokens: $orderedTokens) {
    id
    token
    displayOrder
  }
}
    `) as unknown as TypedDocumentString<ReorderTenantTiersWithoutExpectedOrderMutation, ReorderTenantTiersWithoutExpectedOrderMutationVariables>;
export const RolesDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<RolesQuery, RolesQueryVariables>;
export const AdminAuditEventsDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<AdminAuditEventsQuery, AdminAuditEventsQueryVariables>;
export const AuthoritiesDocument = new TypedDocumentString(`
    query Authorities($scope: String) {
  authorities(scope: $scope)
}
    `) as unknown as TypedDocumentString<AuthoritiesQuery, AuthoritiesQueryVariables>;
export const CreateIdentityDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<CreateIdentityMutation, CreateIdentityMutationVariables>;
export const SetIdentityEnabledDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<SetIdentityEnabledMutation, SetIdentityEnabledMutationVariables>;
export const SetSystemRolesDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<SetSystemRolesMutation, SetSystemRolesMutationVariables>;
export const SetPasswordDocument = new TypedDocumentString(`
    mutation SetPassword($email: String!, $password: String!) {
  setPassword(email: $email, password: $password) {
    id
    email
    enabled
  }
}
    `) as unknown as TypedDocumentString<SetPasswordMutation, SetPasswordMutationVariables>;
export const DeleteIdentityDocument = new TypedDocumentString(`
    mutation DeleteIdentity($email: String!) {
  deleteIdentity(email: $email)
}
    `) as unknown as TypedDocumentString<DeleteIdentityMutation, DeleteIdentityMutationVariables>;
export const AddMembershipDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<AddMembershipMutation, AddMembershipMutationVariables>;
export const SetMembershipRolesDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<SetMembershipRolesMutation, SetMembershipRolesMutationVariables>;
export const SetMembershipEnabledDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<SetMembershipEnabledMutation, SetMembershipEnabledMutationVariables>;
export const RemoveMembershipDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<RemoveMembershipMutation, RemoveMembershipMutationVariables>;
export const CreateRoleDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<CreateRoleMutation, CreateRoleMutationVariables>;
export const UpdateRoleDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<UpdateRoleMutation, UpdateRoleMutationVariables>;
export const DeleteRoleDocument = new TypedDocumentString(`
    mutation DeleteRole($scope: String!, $token: String!) {
  deleteRole(scope: $scope, token: $token)
}
    `) as unknown as TypedDocumentString<DeleteRoleMutation, DeleteRoleMutationVariables>;
export const CreateTenantDocument = new TypedDocumentString(`
    mutation CreateTenant($request: AdminTenantCreateRequest!) {
  createTenant(request: $request) {
    ...AdminTenantRecordFields
    revision
  }
}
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
}`) as unknown as TypedDocumentString<CreateTenantMutation, CreateTenantMutationVariables>;
export const CreateTenantWithoutRevisionDocument = new TypedDocumentString(`
    mutation CreateTenantWithoutRevision($request: AdminTenantCreateRequest!) {
  createTenant(request: $request) {
    ...AdminTenantRecordFields
  }
}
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
}`) as unknown as TypedDocumentString<CreateTenantWithoutRevisionMutation, CreateTenantWithoutRevisionMutationVariables>;
export const UpdateTenantDocument = new TypedDocumentString(`
    mutation UpdateTenant($token: String!, $request: AdminTenantUpdateRequest!) {
  updateTenant(token: $token, request: $request) {
    ...AdminTenantRecordFields
    revision
  }
}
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
}`) as unknown as TypedDocumentString<UpdateTenantMutation, UpdateTenantMutationVariables>;
export const UpdateTenantWithoutRevisionDocument = new TypedDocumentString(`
    mutation UpdateTenantWithoutRevision($token: String!, $request: AdminTenantUpdateRequest!) {
  updateTenant(token: $token, request: $request) {
    ...AdminTenantRecordFields
  }
}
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
}`) as unknown as TypedDocumentString<UpdateTenantWithoutRevisionMutation, UpdateTenantWithoutRevisionMutationVariables>;
export const SetTenantEnabledDocument = new TypedDocumentString(`
    mutation SetTenantEnabled($token: String!, $enabled: Boolean!) {
  setTenantEnabled(token: $token, enabled: $enabled) {
    ...AdminTenantRecordFields
    revision
  }
}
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
}`) as unknown as TypedDocumentString<SetTenantEnabledMutation, SetTenantEnabledMutationVariables>;
export const SetTenantEnabledWithoutRevisionDocument = new TypedDocumentString(`
    mutation SetTenantEnabledWithoutRevision($token: String!, $enabled: Boolean!) {
  setTenantEnabled(token: $token, enabled: $enabled) {
    ...AdminTenantRecordFields
  }
}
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
}`) as unknown as TypedDocumentString<SetTenantEnabledWithoutRevisionMutation, SetTenantEnabledWithoutRevisionMutationVariables>;
export const SetTenantSsoEnforcedDocument = new TypedDocumentString(`
    mutation SetTenantSsoEnforced($tenant: String!, $enforced: Boolean!) {
  setTenantSsoEnforced(tenant: $tenant, enforced: $enforced) {
    token
    ssoEnforced
  }
}
    `) as unknown as TypedDocumentString<SetTenantSsoEnforcedMutation, SetTenantSsoEnforcedMutationVariables>;
export const SetTenantMfaRequiredDocument = new TypedDocumentString(`
    mutation SetTenantMfaRequired($tenant: String!, $required: Boolean!) {
  setTenantMfaRequired(tenant: $tenant, required: $required) {
    token
    mfaRequired
    mfaRequiredByTier
  }
}
    `) as unknown as TypedDocumentString<SetTenantMfaRequiredMutation, SetTenantMfaRequiredMutationVariables>;
export const ResetIdentityMfaDocument = new TypedDocumentString(`
    mutation ResetIdentityMfa($email: String!, $newPassword: String) {
  resetIdentityMfa(email: $email, newPassword: $newPassword) {
    id
    email
    mfaEnabled
  }
}
    `) as unknown as TypedDocumentString<ResetIdentityMfaMutation, ResetIdentityMfaMutationVariables>;
export const DeleteTenantDocument = new TypedDocumentString(`
    mutation DeleteTenant($token: String!) {
  deleteTenant(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteTenantMutation, DeleteTenantMutationVariables>;
export const TenantDeletionDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<TenantDeletionQuery, TenantDeletionQueryVariables>;
export const TenantDeletionsDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<TenantDeletionsQuery, TenantDeletionsQueryVariables>;
export const AdminFunctionalAreasDocument = new TypedDocumentString(`
    query AdminFunctionalAreas {
  functionalAreas
}
    `) as unknown as TypedDocumentString<AdminFunctionalAreasQuery, AdminFunctionalAreasQueryVariables>;
export const IdpConnectionsDocument = new TypedDocumentString(`
    query IdpConnections {
  idpConnections {
    token
    name
    kind
    enabled
    issuer
    hasSecret
    tenants
    domains {
      domain
    }
    discovery {
      approved
      fingerprint
    }
  }
}
    `) as unknown as TypedDocumentString<IdpConnectionsQuery, IdpConnectionsQueryVariables>;
export const IdpConnectionDocument = new TypedDocumentString(`
    query IdpConnection($token: String!) {
  idpConnection(token: $token) {
    token
    name
    kind
    enabled
    issuer
    clientId
    hasSecret
    scopes
    emailClaim
    requiredClaims {
      name
      value
    }
    requiredAmr
    domains {
      domain
      verifiedAt
      verifiedBy
    }
    tenants
    callbackUrl
    providerSignOut
    signOutReturnUrls
    caCertificates {
      fingerprintSha256
      subject
      issuer
      notBefore
      notAfter
      isCa
    }
    discovery {
      authorizationEndpoint
      tokenEndpoint
      jwksUri
      endSessionEndpoint
      fetchedAt
      fingerprint
      approved
      approvedBy
      approvedAt
    }
    createdAt
    updatedAt
  }
}
    `) as unknown as TypedDocumentString<IdpConnectionQuery, IdpConnectionQueryVariables>;
export const SsoLinkRequestsDocument = new TypedDocumentString(`
    query SsoLinkRequests {
  ssoLinkRequests {
    id
    connection
    subject
    email
    createdAt
    identityExists
    subjectChanged
    manualMemberships
  }
}
    `) as unknown as TypedDocumentString<SsoLinkRequestsQuery, SsoLinkRequestsQueryVariables>;
export const CreateIdpConnectionDocument = new TypedDocumentString(`
    mutation CreateIdpConnection($request: IdpConnectionCreateRequest!) {
  createIdpConnection(request: $request) {
    token
  }
}
    `) as unknown as TypedDocumentString<CreateIdpConnectionMutation, CreateIdpConnectionMutationVariables>;
export const UpdateIdpConnectionDocument = new TypedDocumentString(`
    mutation UpdateIdpConnection($token: String!, $request: IdpConnectionUpdateRequest!) {
  updateIdpConnection(token: $token, request: $request) {
    token
  }
}
    `) as unknown as TypedDocumentString<UpdateIdpConnectionMutation, UpdateIdpConnectionMutationVariables>;
export const SetIdpRequiredClaimsDocument = new TypedDocumentString(`
    mutation SetIdpRequiredClaims($token: String!, $claims: [IdpClaimRequirementInput!]!) {
  setIdpRequiredClaims(token: $token, claims: $claims) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetIdpRequiredClaimsMutation, SetIdpRequiredClaimsMutationVariables>;
export const DeleteIdpConnectionDocument = new TypedDocumentString(`
    mutation DeleteIdpConnection($token: String!) {
  deleteIdpConnection(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteIdpConnectionMutation, DeleteIdpConnectionMutationVariables>;
export const SetIdpConnectionSecretDocument = new TypedDocumentString(`
    mutation SetIdpConnectionSecret($token: String!, $secret: String!) {
  setIdpConnectionSecret(token: $token, secret: $secret) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetIdpConnectionSecretMutation, SetIdpConnectionSecretMutationVariables>;
export const SetIdpCaBundleDocument = new TypedDocumentString(`
    mutation SetIdpCaBundle($token: String!, $caBundle: String!) {
  setIdpCaBundle(token: $token, caBundle: $caBundle) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetIdpCaBundleMutation, SetIdpCaBundleMutationVariables>;
export const SetIdpConnectionTenantsDocument = new TypedDocumentString(`
    mutation SetIdpConnectionTenants($token: String!, $tenants: [String!]!) {
  setIdpConnectionTenants(token: $token, tenants: $tenants) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetIdpConnectionTenantsMutation, SetIdpConnectionTenantsMutationVariables>;
export const AddIdpDomainDocument = new TypedDocumentString(`
    mutation AddIdpDomain($token: String!, $domain: String!) {
  addIdpDomain(token: $token, domain: $domain) {
    token
  }
}
    `) as unknown as TypedDocumentString<AddIdpDomainMutation, AddIdpDomainMutationVariables>;
export const RemoveIdpDomainDocument = new TypedDocumentString(`
    mutation RemoveIdpDomain($token: String!, $domain: String!) {
  removeIdpDomain(token: $token, domain: $domain) {
    token
  }
}
    `) as unknown as TypedDocumentString<RemoveIdpDomainMutation, RemoveIdpDomainMutationVariables>;
export const RefreshIdpDiscoveryDocument = new TypedDocumentString(`
    mutation RefreshIdpDiscovery($token: String!) {
  refreshIdpDiscovery(token: $token) {
    token
  }
}
    `) as unknown as TypedDocumentString<RefreshIdpDiscoveryMutation, RefreshIdpDiscoveryMutationVariables>;
export const ApproveIdpDiscoveryDocument = new TypedDocumentString(`
    mutation ApproveIdpDiscovery($token: String!, $fingerprint: String!) {
  approveIdpDiscovery(token: $token, fingerprint: $fingerprint) {
    token
  }
}
    `) as unknown as TypedDocumentString<ApproveIdpDiscoveryMutation, ApproveIdpDiscoveryMutationVariables>;
export const ApproveSsoLinkRequestDocument = new TypedDocumentString(`
    mutation ApproveSsoLinkRequest($id: ID!, $membershipDisposition: String) {
  approveSsoLinkRequest(id: $id, membershipDisposition: $membershipDisposition)
}
    `) as unknown as TypedDocumentString<ApproveSsoLinkRequestMutation, ApproveSsoLinkRequestMutationVariables>;
export const RejectSsoLinkRequestDocument = new TypedDocumentString(`
    mutation RejectSsoLinkRequest($id: ID!) {
  rejectSsoLinkRequest(id: $id)
}
    `) as unknown as TypedDocumentString<RejectSsoLinkRequestMutation, RejectSsoLinkRequestMutationVariables>;
export const SsoPreviewsDocument = new TypedDocumentString(`
    query SsoPreviews {
  ssoPreviews {
    saml
    scim
  }
}
    `) as unknown as TypedDocumentString<SsoPreviewsQuery, SsoPreviewsQueryVariables>;
export const SamlConnectionsDocument = new TypedDocumentString(`
    query SamlConnections {
  samlConnections {
    token
    name
    tenant
    entityId
    enabled
    domains {
      domain
    }
  }
}
    `) as unknown as TypedDocumentString<SamlConnectionsQuery, SamlConnectionsQueryVariables>;
export const SamlConnectionDocument = new TypedDocumentString(`
    query SamlConnection($token: String!) {
  samlConnection(token: $token) {
    token
    name
    tenant
    entityId
    ssoUrl
    ssoUrlApprovedBy
    ssoUrlApprovedAt
    pendingSsoUrl
    trustRevision
    enabled
    authnContexts
    domains {
      domain
      verifiedAt
      verifiedBy
    }
    certificates {
      fingerprintSha256
      subject
      notBefore
      notAfter
      state
      trusted
      stagedBy
      stagedAt
      confirmedBy
      confirmedAt
      retiredBy
      retiredAt
    }
  }
}
    `) as unknown as TypedDocumentString<SamlConnectionQuery, SamlConnectionQueryVariables>;
export const SamlServiceProviderDocument = new TypedDocumentString(`
    query SamlServiceProvider($token: String!) {
  samlServiceProvider(token: $token) {
    entityId
    acsUrl
    metadata
  }
}
    `) as unknown as TypedDocumentString<SamlServiceProviderQuery, SamlServiceProviderQueryVariables>;
export const CreateSamlConnectionDocument = new TypedDocumentString(`
    mutation CreateSamlConnection($request: SamlConnectionCreateRequest!) {
  createSamlConnection(request: $request) {
    token
  }
}
    `) as unknown as TypedDocumentString<CreateSamlConnectionMutation, CreateSamlConnectionMutationVariables>;
export const ImportSamlMetadataDocument = new TypedDocumentString(`
    mutation ImportSamlMetadata($token: String!, $metadata: String!) {
  importSamlMetadata(token: $token, metadata: $metadata) {
    token
  }
}
    `) as unknown as TypedDocumentString<ImportSamlMetadataMutation, ImportSamlMetadataMutationVariables>;
export const ApproveSamlEndpointDocument = new TypedDocumentString(`
    mutation ApproveSamlEndpoint($token: String!, $ssoUrl: String!, $trustRevision: Int!) {
  approveSamlEndpoint(
    token: $token
    ssoUrl: $ssoUrl
    trustRevision: $trustRevision
  ) {
    token
  }
}
    `) as unknown as TypedDocumentString<ApproveSamlEndpointMutation, ApproveSamlEndpointMutationVariables>;
export const ConfirmSamlCertificateDocument = new TypedDocumentString(`
    mutation ConfirmSamlCertificate($token: String!, $fingerprintSha256: String!, $trustRevision: Int!) {
  confirmSamlCertificate(
    token: $token
    fingerprintSha256: $fingerprintSha256
    trustRevision: $trustRevision
  ) {
    token
  }
}
    `) as unknown as TypedDocumentString<ConfirmSamlCertificateMutation, ConfirmSamlCertificateMutationVariables>;
export const SetSamlAuthnContextsDocument = new TypedDocumentString(`
    mutation SetSamlAuthnContexts($token: String!, $authnContexts: [String!]!, $trustRevision: Int!) {
  setSamlAuthnContexts(
    token: $token
    authnContexts: $authnContexts
    trustRevision: $trustRevision
  ) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetSamlAuthnContextsMutation, SetSamlAuthnContextsMutationVariables>;
export const EnableSamlConnectionDocument = new TypedDocumentString(`
    mutation EnableSamlConnection($token: String!, $trustRevision: Int!) {
  enableSamlConnection(token: $token, trustRevision: $trustRevision) {
    token
  }
}
    `) as unknown as TypedDocumentString<EnableSamlConnectionMutation, EnableSamlConnectionMutationVariables>;
export const RetireSamlCertificateDocument = new TypedDocumentString(`
    mutation RetireSamlCertificate($token: String!, $fingerprintSha256: String!) {
  retireSamlCertificate(token: $token, fingerprintSha256: $fingerprintSha256) {
    token
  }
}
    `) as unknown as TypedDocumentString<RetireSamlCertificateMutation, RetireSamlCertificateMutationVariables>;
export const DisableSamlConnectionDocument = new TypedDocumentString(`
    mutation DisableSamlConnection($token: String!) {
  disableSamlConnection(token: $token) {
    token
  }
}
    `) as unknown as TypedDocumentString<DisableSamlConnectionMutation, DisableSamlConnectionMutationVariables>;
export const AddSamlDomainDocument = new TypedDocumentString(`
    mutation AddSamlDomain($token: String!, $domain: String!) {
  addSamlDomain(token: $token, domain: $domain) {
    token
  }
}
    `) as unknown as TypedDocumentString<AddSamlDomainMutation, AddSamlDomainMutationVariables>;
export const RemoveSamlDomainDocument = new TypedDocumentString(`
    mutation RemoveSamlDomain($token: String!, $domain: String!) {
  removeSamlDomain(token: $token, domain: $domain) {
    token
  }
}
    `) as unknown as TypedDocumentString<RemoveSamlDomainMutation, RemoveSamlDomainMutationVariables>;
export const DeleteSamlConnectionDocument = new TypedDocumentString(`
    mutation DeleteSamlConnection($token: String!) {
  deleteSamlConnection(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteSamlConnectionMutation, DeleteSamlConnectionMutationVariables>;
export const LinkIdentityDocument = new TypedDocumentString(`
    mutation LinkIdentity($email: String!, $connection: String!, $subject: String!) {
  linkIdentity(email: $email, connection: $connection, subject: $subject)
}
    `) as unknown as TypedDocumentString<LinkIdentityMutation, LinkIdentityMutationVariables>;
export const UnlinkIdentityDocument = new TypedDocumentString(`
    mutation UnlinkIdentity($email: String!, $connection: String!) {
  unlinkIdentity(email: $email, connection: $connection)
}
    `) as unknown as TypedDocumentString<UnlinkIdentityMutation, UnlinkIdentityMutationVariables>;
export const ScimDirectoryDocument = new TypedDocumentString(`
    query ScimDirectory($token: String!) {
  scimDirectory(token: $token) {
    id
    tenant
    endpoint
    grantsFromScim
    userCount
    groupCount
    createdAt
    tokens {
      id
      createdAt
      createdBy
      expiresAt
      revokedAt
    }
  }
}
    `) as unknown as TypedDocumentString<ScimDirectoryQuery, ScimDirectoryQueryVariables>;
export const CreateScimDirectoryDocument = new TypedDocumentString(`
    mutation CreateScimDirectory($token: String!) {
  createScimDirectory(token: $token) {
    tenant
  }
}
    `) as unknown as TypedDocumentString<CreateScimDirectoryMutation, CreateScimDirectoryMutationVariables>;
export const IssueScimTokenDocument = new TypedDocumentString(`
    mutation IssueScimToken($token: String!, $directory: ID!, $expiresInDays: Int!) {
  issueScimToken(
    token: $token
    directory: $directory
    expiresInDays: $expiresInDays
  ) {
    id
    value
  }
}
    `) as unknown as TypedDocumentString<IssueScimTokenMutation, IssueScimTokenMutationVariables>;
export const RevokeScimTokenDocument = new TypedDocumentString(`
    mutation RevokeScimToken($token: String!, $tokenId: ID!) {
  revokeScimToken(token: $token, tokenId: $tokenId)
}
    `) as unknown as TypedDocumentString<RevokeScimTokenMutation, RevokeScimTokenMutationVariables>;
export const SetScimGrantsDocument = new TypedDocumentString(`
    mutation SetScimGrants($token: String!, $directory: ID!, $enabled: Boolean!) {
  setScimGrants(token: $token, directory: $directory, enabled: $enabled) {
    tenant
  }
}
    `) as unknown as TypedDocumentString<SetScimGrantsMutation, SetScimGrantsMutationVariables>;
export const DeleteScimDirectoryDocument = new TypedDocumentString(`
    mutation DeleteScimDirectory($token: String!, $directory: ID!, $confirm: String!) {
  deleteScimDirectory(token: $token, directory: $directory, confirm: $confirm)
}
    `) as unknown as TypedDocumentString<DeleteScimDirectoryMutation, DeleteScimDirectoryMutationVariables>;
export const OidcRoleMappingsDocument = new TypedDocumentString(`
    query OidcRoleMappings($token: String!) {
  idpConnection(token: $token) {
    roleMappings {
      tenant
      group
      role
      fullAuthority
    }
  }
}
    `) as unknown as TypedDocumentString<OidcRoleMappingsQuery, OidcRoleMappingsQueryVariables>;
export const SamlRoleMappingsDocument = new TypedDocumentString(`
    query SamlRoleMappings($token: String!) {
  samlConnection(token: $token) {
    roleMappings {
      tenant
      group
      role
      fullAuthority
    }
  }
}
    `) as unknown as TypedDocumentString<SamlRoleMappingsQuery, SamlRoleMappingsQueryVariables>;
export const SetOidcRoleMappingsDocument = new TypedDocumentString(`
    mutation SetOidcRoleMappings($token: String!, $tenant: String!, $mappings: [IdpRoleMappingInput!]!, $expectedMappings: [IdpRoleMappingInput!]!, $acknowledgeFullAuthority: Boolean) {
  setIdpRoleMappings(
    connection: $token
    tenant: $tenant
    mappings: $mappings
    expectedMappings: $expectedMappings
    acknowledgeFullAuthority: $acknowledgeFullAuthority
  ) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetOidcRoleMappingsMutation, SetOidcRoleMappingsMutationVariables>;
export const SetSamlRoleMappingsDocument = new TypedDocumentString(`
    mutation SetSamlRoleMappings($token: String!, $mappings: [IdpRoleMappingInput!]!, $expectedMappings: [IdpRoleMappingInput!]!, $acknowledgeFullAuthority: Boolean) {
  setSamlRoleMappings(
    token: $token
    mappings: $mappings
    expectedMappings: $expectedMappings
    acknowledgeFullAuthority: $acknowledgeFullAuthority
  ) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetSamlRoleMappingsMutation, SetSamlRoleMappingsMutationVariables>;