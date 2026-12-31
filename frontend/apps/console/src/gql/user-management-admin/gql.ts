/* eslint-disable */
import * as types from './graphql';



/**
 * Map of all GraphQL operations in the project.
 *
 * This map has several performance disadvantages:
 * 1. It is not tree-shakeable, so it will include all operations in the project.
 * 2. It is not minifiable, so the string of a GraphQL query will be multiple times inside the bundle.
 * 3. It does not support dead code elimination, so it will add unused operations.
 *
 * Therefore it is highly recommended to use the babel or swc plugin for production.
 * Learn more about it here: https://the-guild.dev/graphql/codegen/plugins/presets/preset-client#reducing-bundle-size
 */
type Documents = {
    "\n  query Identities {\n    identities {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      # Whether the identity has two-factor authentication on (a password sign-in asks for a code).\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.IdentitiesDocument,
    "\n  fragment AdminTenantListFields on AdminTenant {\n    id\n    token\n    name\n    enabled\n    # The deletion lifecycle. Deleting a tenant does not remove it on the spot: the\n    # row survives while its data is reclaimed across every functional area, holding\n    # its token so nothing can be created at it in the meantime — every area stores\n    # that tenant's rows under the token, and a tenant created at it too early would\n    # inherit them. The row (and the token) go once the reclamation finishes.\n    purgeState\n    purgeEpoch\n    # Whether the tenant's people must sign in through single sign-on.\n    ssoEnforced\n    # The tenant's own second-factor requirement, and whether its tier requires one (which\n    # no tenant setting can turn off).\n    mfaRequired\n    mfaRequiredByTier\n    tier {\n      token\n      name\n      color\n    }\n    config\n    ingestReadingsPerSecond\n    ingestBurst\n    outboundCallsPerSecond\n    outboundBurst\n    aiExternalEnabled\n    aiInferenceRequestsPerMinute\n    aiInferenceBurst\n    provisioningRegistrationsPerSecond\n    provisioningBurst\n    # 🔴 Selected so the edit form can SHOW them — and, because TenantForm restates\n    # every field it renders on every save, so it can carry them over rather than\n    # sending a null for a value it never read.\n    #\n    # This used to be the only thing standing between an unrelated edit and an erased\n    # ceiling: updateTenant was a full replace, so a field this query did not read back\n    # was a field the next save silently cleared. It was first written here for\n    # heldCommandCeiling with shedPriority left out for a release, which is exactly the\n    # failure it describes. The server now leaves an omitted field alone, so the\n    # failure mode is bounded to the fields the form does render — but a form that\n    # renders a field it cannot read back still shows a blank and then clears it, so\n    # every override above stays selected.\n    heldCommandCeiling\n    shedPriority\n    geoFencePositionCeiling\n    geoFenceCeiling\n    geoFencePositionBudget\n    # What the tenant is ACTUALLY metered at, with the provenance that makes it\n    # readable as tier + delta (ADR-065 decision 7). Resolved server-side by the\n    # same cascade the data plane reads its ceilings through — deliberately not\n    # recomputed here from the fields above, which would be a second implementation\n    # that eventually tells an operator something the platform does not do.\n    #\n    # Selected only on this query, not on the tenant-returning mutations: the one\n    # screen that renders it reads through listTenants and reloads after a write.\n    effectiveSettings {\n      dimension {\n        name\n        label\n        rateUnit\n      }\n      rate {\n        source\n        value\n        tier\n        override\n      }\n      burst {\n        source\n        value\n        tier\n        override\n      }\n    }\n    effectiveScalarSettings {\n      key\n      label\n      source\n      value\n      tier\n      override\n    }\n    createdAt\n    updatedAt\n  }\n": typeof types.AdminTenantListFieldsFragmentDoc,
    "\n  query Tenants {\n    tenants {\n      ...AdminTenantListFields\n      revision\n    }\n  }\n": typeof types.TenantsDocument,
    "\n  query TenantsWithoutRevision {\n    tenants {\n      ...AdminTenantListFields\n    }\n  }\n": typeof types.TenantsWithoutRevisionDocument,
    "\n  query GovernanceDimensions {\n    governanceDimensions {\n      name\n      label\n      rateField\n      burstField\n      rateUnit\n    }\n  }\n": typeof types.GovernanceDimensionsDocument,
    "\n  query TenantTiers {\n    tenantTiers {\n      id\n      token\n      name\n      description\n      color\n      displayOrder\n    }\n  }\n": typeof types.TenantTiersDocument,
    "\n  fragment AdminTenantTierDetailFields on AdminTenantTier {\n    id\n    token\n    name\n    description\n    config\n    color\n    displayOrder\n    tenantCount\n    createdAt\n    updatedAt\n  }\n": typeof types.AdminTenantTierDetailFieldsFragmentDoc,
    "\n  query TenantTierCatalog {\n    tenantTiers {\n      ...AdminTenantTierDetailFields\n      revision\n    }\n  }\n": typeof types.TenantTierCatalogDocument,
    "\n  query TenantTierCatalogWithoutRevision {\n    tenantTiers {\n      ...AdminTenantTierDetailFields\n    }\n  }\n": typeof types.TenantTierCatalogWithoutRevisionDocument,
    "\n  mutation CreateTenantTier($request: AdminTenantTierCreateRequest!) {\n    createTenantTier(request: $request) {\n      ...AdminTenantTierDetailFields\n      revision\n    }\n  }\n": typeof types.CreateTenantTierDocument,
    "\n  mutation CreateTenantTierWithoutRevision($request: AdminTenantTierCreateRequest!) {\n    createTenantTier(request: $request) {\n      ...AdminTenantTierDetailFields\n    }\n  }\n": typeof types.CreateTenantTierWithoutRevisionDocument,
    "\n  mutation UpdateTenantTier($token: String!, $request: AdminTenantTierUpdateRequest!) {\n    updateTenantTier(token: $token, request: $request) {\n      ...AdminTenantTierDetailFields\n      revision\n    }\n  }\n": typeof types.UpdateTenantTierDocument,
    "\n  mutation UpdateTenantTierWithoutRevision($token: String!, $request: AdminTenantTierUpdateRequest!) {\n    updateTenantTier(token: $token, request: $request) {\n      ...AdminTenantTierDetailFields\n    }\n  }\n": typeof types.UpdateTenantTierWithoutRevisionDocument,
    "\n  mutation DeleteTenantTier($token: String!) {\n    deleteTenantTier(token: $token)\n  }\n": typeof types.DeleteTenantTierDocument,
    "\n  query TierColorPalette {\n    tierColorPalette {\n      colors\n    }\n  }\n": typeof types.TierColorPaletteDocument,
    "\n  mutation ReorderTenantTiers($orderedTokens: [String!]!, $expectedOrder: [String!]!) {\n    reorderTenantTiers(orderedTokens: $orderedTokens, expectedOrder: $expectedOrder) {\n      id\n      token\n      displayOrder\n    }\n  }\n": typeof types.ReorderTenantTiersDocument,
    "\n  mutation ReorderTenantTiersWithoutExpectedOrder($orderedTokens: [String!]!) {\n    reorderTenantTiers(orderedTokens: $orderedTokens) {\n      id\n      token\n      displayOrder\n    }\n  }\n": typeof types.ReorderTenantTiersWithoutExpectedOrderDocument,
    "\n  query Roles($scope: String) {\n    roles(scope: $scope) {\n      id\n      scope\n      token\n      name\n      description\n      authorities\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.RolesDocument,
    "\n  query AdminAuditEvents($criteria: AdminAuditEventSearchCriteria!) {\n    auditEvents(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        category\n        tenant\n        actor\n        operation\n        tableName\n        entityPk\n        entityLabel\n        rowsAffected\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.AdminAuditEventsDocument,
    "\n  query Authorities($scope: String) {\n    authorities(scope: $scope)\n  }\n": typeof types.AuthoritiesDocument,
    "\n  mutation CreateIdentity($request: AdminIdentityCreateRequest!) {\n    createIdentity(request: $request) {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.CreateIdentityDocument,
    "\n  mutation SetIdentityEnabled($email: String!, $enabled: Boolean!) {\n    setIdentityEnabled(email: $email, enabled: $enabled) {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.SetIdentityEnabledDocument,
    "\n  mutation SetSystemRoles($email: String!, $roleTokens: [String!]!) {\n    setSystemRoles(email: $email, roleTokens: $roleTokens) {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.SetSystemRolesDocument,
    "\n  mutation SetPassword($email: String!, $password: String!) {\n    setPassword(email: $email, password: $password) {\n      id\n      email\n      enabled\n    }\n  }\n": typeof types.SetPasswordDocument,
    "\n  mutation DeleteIdentity($email: String!) {\n    deleteIdentity(email: $email)\n  }\n": typeof types.DeleteIdentityDocument,
    "\n  mutation AddMembership($email: String!, $tenant: String!, $roleTokens: [String!]!) {\n    addMembership(email: $email, tenant: $tenant, roleTokens: $roleTokens) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n": typeof types.AddMembershipDocument,
    "\n  mutation SetMembershipRoles($email: String!, $tenant: String!, $roleTokens: [String!]!) {\n    setMembershipRoles(email: $email, tenant: $tenant, roleTokens: $roleTokens) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n": typeof types.SetMembershipRolesDocument,
    "\n  mutation SetMembershipEnabled($email: String!, $tenant: String!, $enabled: Boolean!) {\n    setMembershipEnabled(email: $email, tenant: $tenant, enabled: $enabled) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n": typeof types.SetMembershipEnabledDocument,
    "\n  mutation RemoveMembership($email: String!, $tenant: String!) {\n    removeMembership(email: $email, tenant: $tenant) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n": typeof types.RemoveMembershipDocument,
    "\n  mutation CreateRole($request: AdminRoleCreateRequest!) {\n    createRole(request: $request) {\n      id\n      scope\n      token\n      name\n      description\n      authorities\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.CreateRoleDocument,
    "\n  mutation UpdateRole($scope: String!, $token: String!, $request: AdminRoleUpdateRequest!) {\n    updateRole(scope: $scope, token: $token, request: $request) {\n      id\n      scope\n      token\n      name\n      description\n      authorities\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.UpdateRoleDocument,
    "\n  mutation DeleteRole($scope: String!, $token: String!) {\n    deleteRole(scope: $scope, token: $token)\n  }\n": typeof types.DeleteRoleDocument,
    "\n  fragment AdminTenantRecordFields on AdminTenant {\n    id\n    token\n    name\n    enabled\n    tier {\n      token\n      name\n      color\n    }\n    config\n    ingestReadingsPerSecond\n    ingestBurst\n    outboundCallsPerSecond\n    outboundBurst\n    aiExternalEnabled\n    aiInferenceRequestsPerMinute\n    aiInferenceBurst\n    provisioningRegistrationsPerSecond\n    provisioningBurst\n    heldCommandCeiling\n    shedPriority\n    geoFencePositionCeiling\n    geoFenceCeiling\n    geoFencePositionBudget\n    createdAt\n    updatedAt\n  }\n": typeof types.AdminTenantRecordFieldsFragmentDoc,
    "\n  mutation CreateTenant($request: AdminTenantCreateRequest!) {\n    createTenant(request: $request) {\n      ...AdminTenantRecordFields\n      revision\n    }\n  }\n": typeof types.CreateTenantDocument,
    "\n  mutation CreateTenantWithoutRevision($request: AdminTenantCreateRequest!) {\n    createTenant(request: $request) {\n      ...AdminTenantRecordFields\n    }\n  }\n": typeof types.CreateTenantWithoutRevisionDocument,
    "\n  mutation UpdateTenant($token: String!, $request: AdminTenantUpdateRequest!) {\n    updateTenant(token: $token, request: $request) {\n      ...AdminTenantRecordFields\n      revision\n    }\n  }\n": typeof types.UpdateTenantDocument,
    "\n  mutation UpdateTenantWithoutRevision($token: String!, $request: AdminTenantUpdateRequest!) {\n    updateTenant(token: $token, request: $request) {\n      ...AdminTenantRecordFields\n    }\n  }\n": typeof types.UpdateTenantWithoutRevisionDocument,
    "\n  mutation SetTenantEnabled($token: String!, $enabled: Boolean!) {\n    setTenantEnabled(token: $token, enabled: $enabled) {\n      ...AdminTenantRecordFields\n      revision\n    }\n  }\n": typeof types.SetTenantEnabledDocument,
    "\n  mutation SetTenantEnabledWithoutRevision($token: String!, $enabled: Boolean!) {\n    setTenantEnabled(token: $token, enabled: $enabled) {\n      ...AdminTenantRecordFields\n    }\n  }\n": typeof types.SetTenantEnabledWithoutRevisionDocument,
    "\n  mutation SetTenantSsoEnforced($tenant: String!, $enforced: Boolean!) {\n    setTenantSsoEnforced(tenant: $tenant, enforced: $enforced) {\n      token\n      ssoEnforced\n    }\n  }\n": typeof types.SetTenantSsoEnforcedDocument,
    "\n  mutation SetTenantMfaRequired($tenant: String!, $required: Boolean!) {\n    setTenantMfaRequired(tenant: $tenant, required: $required) {\n      token\n      mfaRequired\n      mfaRequiredByTier\n    }\n  }\n": typeof types.SetTenantMfaRequiredDocument,
    "\n  mutation ResetIdentityMfa($email: String!, $newPassword: String) {\n    resetIdentityMfa(email: $email, newPassword: $newPassword) {\n      id\n      email\n      mfaEnabled\n    }\n  }\n": typeof types.ResetIdentityMfaDocument,
    "\n  mutation DeleteTenant($token: String!) {\n    deleteTenant(token: $token)\n  }\n": typeof types.DeleteTenantDocument,
    "\n  query TenantDeletion($token: String!, $epoch: String) {\n    tenantDeletion(token: $token, epoch: $epoch) {\n      token\n      epoch\n      completedAt\n      rowsErased\n      awaiting\n      elapsesAt\n      blockedBy\n      stores {\n        store\n        complete\n        rowsErased\n        retaining\n        lastError\n        note\n        attemptedAt\n        cleanSince\n      }\n    }\n  }\n": typeof types.TenantDeletionDocument,
    "\n  query TenantDeletions($criteria: TenantDeletionSearchCriteria!) {\n    tenantDeletions(criteria: $criteria) {\n      results {\n        token\n        epoch\n        retainedAuditTenant\n        completedAt\n        rowsErased\n        awaiting\n        elapsesAt\n        blockedBy\n        stores {\n          store\n          complete\n          rowsErased\n          retaining\n          lastError\n          note\n          attemptedAt\n          cleanSince\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.TenantDeletionsDocument,
    "\n  query AdminFunctionalAreas {\n    functionalAreas\n  }\n": typeof types.AdminFunctionalAreasDocument,
    "\n  query IdpConnections {\n    idpConnections {\n      token\n      name\n      kind\n      enabled\n      issuer\n      hasSecret\n      tenants\n      domains {\n        domain\n      }\n      discovery {\n        approved\n        fingerprint\n      }\n    }\n  }\n": typeof types.IdpConnectionsDocument,
    "\n  query IdpConnection($token: String!) {\n    idpConnection(token: $token) {\n      token\n      name\n      kind\n      enabled\n      issuer\n      clientId\n      hasSecret\n      scopes\n      emailClaim\n      requiredClaims {\n        name\n        value\n      }\n      requiredAmr\n      domains {\n        domain\n        verifiedAt\n        verifiedBy\n      }\n      tenants\n      callbackUrl\n      providerSignOut\n      signOutReturnUrls\n      caCertificates {\n        fingerprintSha256\n        subject\n        issuer\n        notBefore\n        notAfter\n        isCa\n      }\n      discovery {\n        authorizationEndpoint\n        tokenEndpoint\n        jwksUri\n        endSessionEndpoint\n        fetchedAt\n        fingerprint\n        approved\n        approvedBy\n        approvedAt\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": typeof types.IdpConnectionDocument,
    "\n  query SsoLinkRequests {\n    ssoLinkRequests {\n      id\n      connection\n      subject\n      email\n      createdAt\n      identityExists\n      subjectChanged\n      manualMemberships\n    }\n  }\n": typeof types.SsoLinkRequestsDocument,
    "\n  mutation CreateIdpConnection($request: IdpConnectionCreateRequest!) {\n    createIdpConnection(request: $request) {\n      token\n    }\n  }\n": typeof types.CreateIdpConnectionDocument,
    "\n  mutation UpdateIdpConnection($token: String!, $request: IdpConnectionUpdateRequest!) {\n    updateIdpConnection(token: $token, request: $request) {\n      token\n    }\n  }\n": typeof types.UpdateIdpConnectionDocument,
    "\n  mutation SetIdpRequiredClaims($token: String!, $claims: [IdpClaimRequirementInput!]!) {\n    setIdpRequiredClaims(token: $token, claims: $claims) {\n      token\n    }\n  }\n": typeof types.SetIdpRequiredClaimsDocument,
    "\n  mutation DeleteIdpConnection($token: String!) {\n    deleteIdpConnection(token: $token)\n  }\n": typeof types.DeleteIdpConnectionDocument,
    "\n  mutation SetIdpConnectionSecret($token: String!, $secret: String!) {\n    setIdpConnectionSecret(token: $token, secret: $secret) {\n      token\n    }\n  }\n": typeof types.SetIdpConnectionSecretDocument,
    "\n  mutation SetIdpCaBundle($token: String!, $caBundle: String!) {\n    setIdpCaBundle(token: $token, caBundle: $caBundle) {\n      token\n    }\n  }\n": typeof types.SetIdpCaBundleDocument,
    "\n  mutation SetIdpConnectionTenants($token: String!, $tenants: [String!]!) {\n    setIdpConnectionTenants(token: $token, tenants: $tenants) {\n      token\n    }\n  }\n": typeof types.SetIdpConnectionTenantsDocument,
    "\n  mutation AddIdpDomain($token: String!, $domain: String!) {\n    addIdpDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n": typeof types.AddIdpDomainDocument,
    "\n  mutation RemoveIdpDomain($token: String!, $domain: String!) {\n    removeIdpDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n": typeof types.RemoveIdpDomainDocument,
    "\n  mutation RefreshIdpDiscovery($token: String!) {\n    refreshIdpDiscovery(token: $token) {\n      token\n    }\n  }\n": typeof types.RefreshIdpDiscoveryDocument,
    "\n  mutation ApproveIdpDiscovery($token: String!, $fingerprint: String!) {\n    approveIdpDiscovery(token: $token, fingerprint: $fingerprint) {\n      token\n    }\n  }\n": typeof types.ApproveIdpDiscoveryDocument,
    "\n  mutation ApproveSsoLinkRequest($id: ID!, $membershipDisposition: String) {\n    approveSsoLinkRequest(id: $id, membershipDisposition: $membershipDisposition)\n  }\n": typeof types.ApproveSsoLinkRequestDocument,
    "\n  mutation RejectSsoLinkRequest($id: ID!) {\n    rejectSsoLinkRequest(id: $id)\n  }\n": typeof types.RejectSsoLinkRequestDocument,
    "\n  query SsoPreviews {\n    ssoPreviews {\n      saml\n      scim\n    }\n  }\n": typeof types.SsoPreviewsDocument,
    "\n  query SamlConnections {\n    samlConnections {\n      token\n      name\n      tenant\n      entityId\n      enabled\n      domains {\n        domain\n      }\n    }\n  }\n": typeof types.SamlConnectionsDocument,
    "\n  query SamlConnection($token: String!) {\n    samlConnection(token: $token) {\n      token\n      name\n      tenant\n      entityId\n      ssoUrl\n      ssoUrlApprovedBy\n      ssoUrlApprovedAt\n      pendingSsoUrl\n      trustRevision\n      enabled\n      authnContexts\n      domains {\n        domain\n        verifiedAt\n        verifiedBy\n      }\n      certificates {\n        fingerprintSha256\n        subject\n        notBefore\n        notAfter\n        state\n        trusted\n        stagedBy\n        stagedAt\n        confirmedBy\n        confirmedAt\n        retiredBy\n        retiredAt\n      }\n    }\n  }\n": typeof types.SamlConnectionDocument,
    "\n  query SamlServiceProvider($token: String!) {\n    samlServiceProvider(token: $token) {\n      entityId\n      acsUrl\n      metadata\n    }\n  }\n": typeof types.SamlServiceProviderDocument,
    "\n  mutation CreateSamlConnection($request: SamlConnectionCreateRequest!) {\n    createSamlConnection(request: $request) {\n      token\n    }\n  }\n": typeof types.CreateSamlConnectionDocument,
    "\n  mutation ImportSamlMetadata($token: String!, $metadata: String!) {\n    importSamlMetadata(token: $token, metadata: $metadata) {\n      token\n    }\n  }\n": typeof types.ImportSamlMetadataDocument,
    "\n  mutation ApproveSamlEndpoint($token: String!, $ssoUrl: String!, $trustRevision: Int!) {\n    approveSamlEndpoint(token: $token, ssoUrl: $ssoUrl, trustRevision: $trustRevision) {\n      token\n    }\n  }\n": typeof types.ApproveSamlEndpointDocument,
    "\n  mutation ConfirmSamlCertificate($token: String!, $fingerprintSha256: String!, $trustRevision: Int!) {\n    confirmSamlCertificate(token: $token, fingerprintSha256: $fingerprintSha256, trustRevision: $trustRevision) {\n      token\n    }\n  }\n": typeof types.ConfirmSamlCertificateDocument,
    "\n  mutation SetSamlAuthnContexts($token: String!, $authnContexts: [String!]!, $trustRevision: Int!) {\n    setSamlAuthnContexts(token: $token, authnContexts: $authnContexts, trustRevision: $trustRevision) {\n      token\n    }\n  }\n": typeof types.SetSamlAuthnContextsDocument,
    "\n  mutation EnableSamlConnection($token: String!, $trustRevision: Int!) {\n    enableSamlConnection(token: $token, trustRevision: $trustRevision) {\n      token\n    }\n  }\n": typeof types.EnableSamlConnectionDocument,
    "\n  mutation RetireSamlCertificate($token: String!, $fingerprintSha256: String!) {\n    retireSamlCertificate(token: $token, fingerprintSha256: $fingerprintSha256) {\n      token\n    }\n  }\n": typeof types.RetireSamlCertificateDocument,
    "\n  mutation DisableSamlConnection($token: String!) {\n    disableSamlConnection(token: $token) {\n      token\n    }\n  }\n": typeof types.DisableSamlConnectionDocument,
    "\n  mutation AddSamlDomain($token: String!, $domain: String!) {\n    addSamlDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n": typeof types.AddSamlDomainDocument,
    "\n  mutation RemoveSamlDomain($token: String!, $domain: String!) {\n    removeSamlDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n": typeof types.RemoveSamlDomainDocument,
    "\n  mutation DeleteSamlConnection($token: String!) {\n    deleteSamlConnection(token: $token)\n  }\n": typeof types.DeleteSamlConnectionDocument,
    "\n  mutation LinkIdentity($email: String!, $connection: String!, $subject: String!) {\n    linkIdentity(email: $email, connection: $connection, subject: $subject)\n  }\n": typeof types.LinkIdentityDocument,
    "\n  mutation UnlinkIdentity($email: String!, $connection: String!) {\n    unlinkIdentity(email: $email, connection: $connection)\n  }\n": typeof types.UnlinkIdentityDocument,
    "\n  query ScimDirectory($token: String!) {\n    scimDirectory(token: $token) {\n      id\n      tenant\n      endpoint\n      grantsFromScim\n      userCount\n      groupCount\n      createdAt\n      tokens {\n        id\n        createdAt\n        createdBy\n        expiresAt\n        revokedAt\n      }\n    }\n  }\n": typeof types.ScimDirectoryDocument,
    "\n  mutation CreateScimDirectory($token: String!) {\n    createScimDirectory(token: $token) {\n      tenant\n    }\n  }\n": typeof types.CreateScimDirectoryDocument,
    "\n  mutation IssueScimToken($token: String!, $directory: ID!, $expiresInDays: Int!) {\n    issueScimToken(token: $token, directory: $directory, expiresInDays: $expiresInDays) {\n      id\n      value\n    }\n  }\n": typeof types.IssueScimTokenDocument,
    "\n  mutation RevokeScimToken($token: String!, $tokenId: ID!) {\n    revokeScimToken(token: $token, tokenId: $tokenId)\n  }\n": typeof types.RevokeScimTokenDocument,
    "\n  mutation SetScimGrants($token: String!, $directory: ID!, $enabled: Boolean!) {\n    setScimGrants(token: $token, directory: $directory, enabled: $enabled) {\n      tenant\n    }\n  }\n": typeof types.SetScimGrantsDocument,
    "\n  mutation DeleteScimDirectory($token: String!, $directory: ID!, $confirm: String!) {\n    deleteScimDirectory(token: $token, directory: $directory, confirm: $confirm)\n  }\n": typeof types.DeleteScimDirectoryDocument,
    "\n  query OidcRoleMappings($token: String!) {\n    idpConnection(token: $token) {\n      roleMappings {\n        tenant\n        group\n        role\n        fullAuthority\n      }\n    }\n  }\n": typeof types.OidcRoleMappingsDocument,
    "\n  query SamlRoleMappings($token: String!) {\n    samlConnection(token: $token) {\n      roleMappings {\n        tenant\n        group\n        role\n        fullAuthority\n      }\n    }\n  }\n": typeof types.SamlRoleMappingsDocument,
    "\n  mutation SetOidcRoleMappings(\n    $token: String!\n    $tenant: String!\n    $mappings: [IdpRoleMappingInput!]!\n    $expectedMappings: [IdpRoleMappingInput!]!\n    $acknowledgeFullAuthority: Boolean\n  ) {\n    setIdpRoleMappings(\n      connection: $token\n      tenant: $tenant\n      mappings: $mappings\n      expectedMappings: $expectedMappings\n      acknowledgeFullAuthority: $acknowledgeFullAuthority\n    ) {\n      token\n    }\n  }\n": typeof types.SetOidcRoleMappingsDocument,
    "\n  mutation SetSamlRoleMappings(\n    $token: String!\n    $mappings: [IdpRoleMappingInput!]!\n    $expectedMappings: [IdpRoleMappingInput!]!\n    $acknowledgeFullAuthority: Boolean\n  ) {\n    setSamlRoleMappings(\n      token: $token\n      mappings: $mappings\n      expectedMappings: $expectedMappings\n      acknowledgeFullAuthority: $acknowledgeFullAuthority\n    ) {\n      token\n    }\n  }\n": typeof types.SetSamlRoleMappingsDocument,
};
const documents: Documents = {
    "\n  query Identities {\n    identities {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      # Whether the identity has two-factor authentication on (a password sign-in asks for a code).\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": types.IdentitiesDocument,
    "\n  fragment AdminTenantListFields on AdminTenant {\n    id\n    token\n    name\n    enabled\n    # The deletion lifecycle. Deleting a tenant does not remove it on the spot: the\n    # row survives while its data is reclaimed across every functional area, holding\n    # its token so nothing can be created at it in the meantime — every area stores\n    # that tenant's rows under the token, and a tenant created at it too early would\n    # inherit them. The row (and the token) go once the reclamation finishes.\n    purgeState\n    purgeEpoch\n    # Whether the tenant's people must sign in through single sign-on.\n    ssoEnforced\n    # The tenant's own second-factor requirement, and whether its tier requires one (which\n    # no tenant setting can turn off).\n    mfaRequired\n    mfaRequiredByTier\n    tier {\n      token\n      name\n      color\n    }\n    config\n    ingestReadingsPerSecond\n    ingestBurst\n    outboundCallsPerSecond\n    outboundBurst\n    aiExternalEnabled\n    aiInferenceRequestsPerMinute\n    aiInferenceBurst\n    provisioningRegistrationsPerSecond\n    provisioningBurst\n    # 🔴 Selected so the edit form can SHOW them — and, because TenantForm restates\n    # every field it renders on every save, so it can carry them over rather than\n    # sending a null for a value it never read.\n    #\n    # This used to be the only thing standing between an unrelated edit and an erased\n    # ceiling: updateTenant was a full replace, so a field this query did not read back\n    # was a field the next save silently cleared. It was first written here for\n    # heldCommandCeiling with shedPriority left out for a release, which is exactly the\n    # failure it describes. The server now leaves an omitted field alone, so the\n    # failure mode is bounded to the fields the form does render — but a form that\n    # renders a field it cannot read back still shows a blank and then clears it, so\n    # every override above stays selected.\n    heldCommandCeiling\n    shedPriority\n    geoFencePositionCeiling\n    geoFenceCeiling\n    geoFencePositionBudget\n    # What the tenant is ACTUALLY metered at, with the provenance that makes it\n    # readable as tier + delta (ADR-065 decision 7). Resolved server-side by the\n    # same cascade the data plane reads its ceilings through — deliberately not\n    # recomputed here from the fields above, which would be a second implementation\n    # that eventually tells an operator something the platform does not do.\n    #\n    # Selected only on this query, not on the tenant-returning mutations: the one\n    # screen that renders it reads through listTenants and reloads after a write.\n    effectiveSettings {\n      dimension {\n        name\n        label\n        rateUnit\n      }\n      rate {\n        source\n        value\n        tier\n        override\n      }\n      burst {\n        source\n        value\n        tier\n        override\n      }\n    }\n    effectiveScalarSettings {\n      key\n      label\n      source\n      value\n      tier\n      override\n    }\n    createdAt\n    updatedAt\n  }\n": types.AdminTenantListFieldsFragmentDoc,
    "\n  query Tenants {\n    tenants {\n      ...AdminTenantListFields\n      revision\n    }\n  }\n": types.TenantsDocument,
    "\n  query TenantsWithoutRevision {\n    tenants {\n      ...AdminTenantListFields\n    }\n  }\n": types.TenantsWithoutRevisionDocument,
    "\n  query GovernanceDimensions {\n    governanceDimensions {\n      name\n      label\n      rateField\n      burstField\n      rateUnit\n    }\n  }\n": types.GovernanceDimensionsDocument,
    "\n  query TenantTiers {\n    tenantTiers {\n      id\n      token\n      name\n      description\n      color\n      displayOrder\n    }\n  }\n": types.TenantTiersDocument,
    "\n  fragment AdminTenantTierDetailFields on AdminTenantTier {\n    id\n    token\n    name\n    description\n    config\n    color\n    displayOrder\n    tenantCount\n    createdAt\n    updatedAt\n  }\n": types.AdminTenantTierDetailFieldsFragmentDoc,
    "\n  query TenantTierCatalog {\n    tenantTiers {\n      ...AdminTenantTierDetailFields\n      revision\n    }\n  }\n": types.TenantTierCatalogDocument,
    "\n  query TenantTierCatalogWithoutRevision {\n    tenantTiers {\n      ...AdminTenantTierDetailFields\n    }\n  }\n": types.TenantTierCatalogWithoutRevisionDocument,
    "\n  mutation CreateTenantTier($request: AdminTenantTierCreateRequest!) {\n    createTenantTier(request: $request) {\n      ...AdminTenantTierDetailFields\n      revision\n    }\n  }\n": types.CreateTenantTierDocument,
    "\n  mutation CreateTenantTierWithoutRevision($request: AdminTenantTierCreateRequest!) {\n    createTenantTier(request: $request) {\n      ...AdminTenantTierDetailFields\n    }\n  }\n": types.CreateTenantTierWithoutRevisionDocument,
    "\n  mutation UpdateTenantTier($token: String!, $request: AdminTenantTierUpdateRequest!) {\n    updateTenantTier(token: $token, request: $request) {\n      ...AdminTenantTierDetailFields\n      revision\n    }\n  }\n": types.UpdateTenantTierDocument,
    "\n  mutation UpdateTenantTierWithoutRevision($token: String!, $request: AdminTenantTierUpdateRequest!) {\n    updateTenantTier(token: $token, request: $request) {\n      ...AdminTenantTierDetailFields\n    }\n  }\n": types.UpdateTenantTierWithoutRevisionDocument,
    "\n  mutation DeleteTenantTier($token: String!) {\n    deleteTenantTier(token: $token)\n  }\n": types.DeleteTenantTierDocument,
    "\n  query TierColorPalette {\n    tierColorPalette {\n      colors\n    }\n  }\n": types.TierColorPaletteDocument,
    "\n  mutation ReorderTenantTiers($orderedTokens: [String!]!, $expectedOrder: [String!]!) {\n    reorderTenantTiers(orderedTokens: $orderedTokens, expectedOrder: $expectedOrder) {\n      id\n      token\n      displayOrder\n    }\n  }\n": types.ReorderTenantTiersDocument,
    "\n  mutation ReorderTenantTiersWithoutExpectedOrder($orderedTokens: [String!]!) {\n    reorderTenantTiers(orderedTokens: $orderedTokens) {\n      id\n      token\n      displayOrder\n    }\n  }\n": types.ReorderTenantTiersWithoutExpectedOrderDocument,
    "\n  query Roles($scope: String) {\n    roles(scope: $scope) {\n      id\n      scope\n      token\n      name\n      description\n      authorities\n      createdAt\n      updatedAt\n    }\n  }\n": types.RolesDocument,
    "\n  query AdminAuditEvents($criteria: AdminAuditEventSearchCriteria!) {\n    auditEvents(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        category\n        tenant\n        actor\n        operation\n        tableName\n        entityPk\n        entityLabel\n        rowsAffected\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.AdminAuditEventsDocument,
    "\n  query Authorities($scope: String) {\n    authorities(scope: $scope)\n  }\n": types.AuthoritiesDocument,
    "\n  mutation CreateIdentity($request: AdminIdentityCreateRequest!) {\n    createIdentity(request: $request) {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": types.CreateIdentityDocument,
    "\n  mutation SetIdentityEnabled($email: String!, $enabled: Boolean!) {\n    setIdentityEnabled(email: $email, enabled: $enabled) {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": types.SetIdentityEnabledDocument,
    "\n  mutation SetSystemRoles($email: String!, $roleTokens: [String!]!) {\n    setSystemRoles(email: $email, roleTokens: $roleTokens) {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": types.SetSystemRolesDocument,
    "\n  mutation SetPassword($email: String!, $password: String!) {\n    setPassword(email: $email, password: $password) {\n      id\n      email\n      enabled\n    }\n  }\n": types.SetPasswordDocument,
    "\n  mutation DeleteIdentity($email: String!) {\n    deleteIdentity(email: $email)\n  }\n": types.DeleteIdentityDocument,
    "\n  mutation AddMembership($email: String!, $tenant: String!, $roleTokens: [String!]!) {\n    addMembership(email: $email, tenant: $tenant, roleTokens: $roleTokens) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n": types.AddMembershipDocument,
    "\n  mutation SetMembershipRoles($email: String!, $tenant: String!, $roleTokens: [String!]!) {\n    setMembershipRoles(email: $email, tenant: $tenant, roleTokens: $roleTokens) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n": types.SetMembershipRolesDocument,
    "\n  mutation SetMembershipEnabled($email: String!, $tenant: String!, $enabled: Boolean!) {\n    setMembershipEnabled(email: $email, tenant: $tenant, enabled: $enabled) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n": types.SetMembershipEnabledDocument,
    "\n  mutation RemoveMembership($email: String!, $tenant: String!) {\n    removeMembership(email: $email, tenant: $tenant) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n": types.RemoveMembershipDocument,
    "\n  mutation CreateRole($request: AdminRoleCreateRequest!) {\n    createRole(request: $request) {\n      id\n      scope\n      token\n      name\n      description\n      authorities\n      createdAt\n      updatedAt\n    }\n  }\n": types.CreateRoleDocument,
    "\n  mutation UpdateRole($scope: String!, $token: String!, $request: AdminRoleUpdateRequest!) {\n    updateRole(scope: $scope, token: $token, request: $request) {\n      id\n      scope\n      token\n      name\n      description\n      authorities\n      createdAt\n      updatedAt\n    }\n  }\n": types.UpdateRoleDocument,
    "\n  mutation DeleteRole($scope: String!, $token: String!) {\n    deleteRole(scope: $scope, token: $token)\n  }\n": types.DeleteRoleDocument,
    "\n  fragment AdminTenantRecordFields on AdminTenant {\n    id\n    token\n    name\n    enabled\n    tier {\n      token\n      name\n      color\n    }\n    config\n    ingestReadingsPerSecond\n    ingestBurst\n    outboundCallsPerSecond\n    outboundBurst\n    aiExternalEnabled\n    aiInferenceRequestsPerMinute\n    aiInferenceBurst\n    provisioningRegistrationsPerSecond\n    provisioningBurst\n    heldCommandCeiling\n    shedPriority\n    geoFencePositionCeiling\n    geoFenceCeiling\n    geoFencePositionBudget\n    createdAt\n    updatedAt\n  }\n": types.AdminTenantRecordFieldsFragmentDoc,
    "\n  mutation CreateTenant($request: AdminTenantCreateRequest!) {\n    createTenant(request: $request) {\n      ...AdminTenantRecordFields\n      revision\n    }\n  }\n": types.CreateTenantDocument,
    "\n  mutation CreateTenantWithoutRevision($request: AdminTenantCreateRequest!) {\n    createTenant(request: $request) {\n      ...AdminTenantRecordFields\n    }\n  }\n": types.CreateTenantWithoutRevisionDocument,
    "\n  mutation UpdateTenant($token: String!, $request: AdminTenantUpdateRequest!) {\n    updateTenant(token: $token, request: $request) {\n      ...AdminTenantRecordFields\n      revision\n    }\n  }\n": types.UpdateTenantDocument,
    "\n  mutation UpdateTenantWithoutRevision($token: String!, $request: AdminTenantUpdateRequest!) {\n    updateTenant(token: $token, request: $request) {\n      ...AdminTenantRecordFields\n    }\n  }\n": types.UpdateTenantWithoutRevisionDocument,
    "\n  mutation SetTenantEnabled($token: String!, $enabled: Boolean!) {\n    setTenantEnabled(token: $token, enabled: $enabled) {\n      ...AdminTenantRecordFields\n      revision\n    }\n  }\n": types.SetTenantEnabledDocument,
    "\n  mutation SetTenantEnabledWithoutRevision($token: String!, $enabled: Boolean!) {\n    setTenantEnabled(token: $token, enabled: $enabled) {\n      ...AdminTenantRecordFields\n    }\n  }\n": types.SetTenantEnabledWithoutRevisionDocument,
    "\n  mutation SetTenantSsoEnforced($tenant: String!, $enforced: Boolean!) {\n    setTenantSsoEnforced(tenant: $tenant, enforced: $enforced) {\n      token\n      ssoEnforced\n    }\n  }\n": types.SetTenantSsoEnforcedDocument,
    "\n  mutation SetTenantMfaRequired($tenant: String!, $required: Boolean!) {\n    setTenantMfaRequired(tenant: $tenant, required: $required) {\n      token\n      mfaRequired\n      mfaRequiredByTier\n    }\n  }\n": types.SetTenantMfaRequiredDocument,
    "\n  mutation ResetIdentityMfa($email: String!, $newPassword: String) {\n    resetIdentityMfa(email: $email, newPassword: $newPassword) {\n      id\n      email\n      mfaEnabled\n    }\n  }\n": types.ResetIdentityMfaDocument,
    "\n  mutation DeleteTenant($token: String!) {\n    deleteTenant(token: $token)\n  }\n": types.DeleteTenantDocument,
    "\n  query TenantDeletion($token: String!, $epoch: String) {\n    tenantDeletion(token: $token, epoch: $epoch) {\n      token\n      epoch\n      completedAt\n      rowsErased\n      awaiting\n      elapsesAt\n      blockedBy\n      stores {\n        store\n        complete\n        rowsErased\n        retaining\n        lastError\n        note\n        attemptedAt\n        cleanSince\n      }\n    }\n  }\n": types.TenantDeletionDocument,
    "\n  query TenantDeletions($criteria: TenantDeletionSearchCriteria!) {\n    tenantDeletions(criteria: $criteria) {\n      results {\n        token\n        epoch\n        retainedAuditTenant\n        completedAt\n        rowsErased\n        awaiting\n        elapsesAt\n        blockedBy\n        stores {\n          store\n          complete\n          rowsErased\n          retaining\n          lastError\n          note\n          attemptedAt\n          cleanSince\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.TenantDeletionsDocument,
    "\n  query AdminFunctionalAreas {\n    functionalAreas\n  }\n": types.AdminFunctionalAreasDocument,
    "\n  query IdpConnections {\n    idpConnections {\n      token\n      name\n      kind\n      enabled\n      issuer\n      hasSecret\n      tenants\n      domains {\n        domain\n      }\n      discovery {\n        approved\n        fingerprint\n      }\n    }\n  }\n": types.IdpConnectionsDocument,
    "\n  query IdpConnection($token: String!) {\n    idpConnection(token: $token) {\n      token\n      name\n      kind\n      enabled\n      issuer\n      clientId\n      hasSecret\n      scopes\n      emailClaim\n      requiredClaims {\n        name\n        value\n      }\n      requiredAmr\n      domains {\n        domain\n        verifiedAt\n        verifiedBy\n      }\n      tenants\n      callbackUrl\n      providerSignOut\n      signOutReturnUrls\n      caCertificates {\n        fingerprintSha256\n        subject\n        issuer\n        notBefore\n        notAfter\n        isCa\n      }\n      discovery {\n        authorizationEndpoint\n        tokenEndpoint\n        jwksUri\n        endSessionEndpoint\n        fetchedAt\n        fingerprint\n        approved\n        approvedBy\n        approvedAt\n      }\n      createdAt\n      updatedAt\n    }\n  }\n": types.IdpConnectionDocument,
    "\n  query SsoLinkRequests {\n    ssoLinkRequests {\n      id\n      connection\n      subject\n      email\n      createdAt\n      identityExists\n      subjectChanged\n      manualMemberships\n    }\n  }\n": types.SsoLinkRequestsDocument,
    "\n  mutation CreateIdpConnection($request: IdpConnectionCreateRequest!) {\n    createIdpConnection(request: $request) {\n      token\n    }\n  }\n": types.CreateIdpConnectionDocument,
    "\n  mutation UpdateIdpConnection($token: String!, $request: IdpConnectionUpdateRequest!) {\n    updateIdpConnection(token: $token, request: $request) {\n      token\n    }\n  }\n": types.UpdateIdpConnectionDocument,
    "\n  mutation SetIdpRequiredClaims($token: String!, $claims: [IdpClaimRequirementInput!]!) {\n    setIdpRequiredClaims(token: $token, claims: $claims) {\n      token\n    }\n  }\n": types.SetIdpRequiredClaimsDocument,
    "\n  mutation DeleteIdpConnection($token: String!) {\n    deleteIdpConnection(token: $token)\n  }\n": types.DeleteIdpConnectionDocument,
    "\n  mutation SetIdpConnectionSecret($token: String!, $secret: String!) {\n    setIdpConnectionSecret(token: $token, secret: $secret) {\n      token\n    }\n  }\n": types.SetIdpConnectionSecretDocument,
    "\n  mutation SetIdpCaBundle($token: String!, $caBundle: String!) {\n    setIdpCaBundle(token: $token, caBundle: $caBundle) {\n      token\n    }\n  }\n": types.SetIdpCaBundleDocument,
    "\n  mutation SetIdpConnectionTenants($token: String!, $tenants: [String!]!) {\n    setIdpConnectionTenants(token: $token, tenants: $tenants) {\n      token\n    }\n  }\n": types.SetIdpConnectionTenantsDocument,
    "\n  mutation AddIdpDomain($token: String!, $domain: String!) {\n    addIdpDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n": types.AddIdpDomainDocument,
    "\n  mutation RemoveIdpDomain($token: String!, $domain: String!) {\n    removeIdpDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n": types.RemoveIdpDomainDocument,
    "\n  mutation RefreshIdpDiscovery($token: String!) {\n    refreshIdpDiscovery(token: $token) {\n      token\n    }\n  }\n": types.RefreshIdpDiscoveryDocument,
    "\n  mutation ApproveIdpDiscovery($token: String!, $fingerprint: String!) {\n    approveIdpDiscovery(token: $token, fingerprint: $fingerprint) {\n      token\n    }\n  }\n": types.ApproveIdpDiscoveryDocument,
    "\n  mutation ApproveSsoLinkRequest($id: ID!, $membershipDisposition: String) {\n    approveSsoLinkRequest(id: $id, membershipDisposition: $membershipDisposition)\n  }\n": types.ApproveSsoLinkRequestDocument,
    "\n  mutation RejectSsoLinkRequest($id: ID!) {\n    rejectSsoLinkRequest(id: $id)\n  }\n": types.RejectSsoLinkRequestDocument,
    "\n  query SsoPreviews {\n    ssoPreviews {\n      saml\n      scim\n    }\n  }\n": types.SsoPreviewsDocument,
    "\n  query SamlConnections {\n    samlConnections {\n      token\n      name\n      tenant\n      entityId\n      enabled\n      domains {\n        domain\n      }\n    }\n  }\n": types.SamlConnectionsDocument,
    "\n  query SamlConnection($token: String!) {\n    samlConnection(token: $token) {\n      token\n      name\n      tenant\n      entityId\n      ssoUrl\n      ssoUrlApprovedBy\n      ssoUrlApprovedAt\n      pendingSsoUrl\n      trustRevision\n      enabled\n      authnContexts\n      domains {\n        domain\n        verifiedAt\n        verifiedBy\n      }\n      certificates {\n        fingerprintSha256\n        subject\n        notBefore\n        notAfter\n        state\n        trusted\n        stagedBy\n        stagedAt\n        confirmedBy\n        confirmedAt\n        retiredBy\n        retiredAt\n      }\n    }\n  }\n": types.SamlConnectionDocument,
    "\n  query SamlServiceProvider($token: String!) {\n    samlServiceProvider(token: $token) {\n      entityId\n      acsUrl\n      metadata\n    }\n  }\n": types.SamlServiceProviderDocument,
    "\n  mutation CreateSamlConnection($request: SamlConnectionCreateRequest!) {\n    createSamlConnection(request: $request) {\n      token\n    }\n  }\n": types.CreateSamlConnectionDocument,
    "\n  mutation ImportSamlMetadata($token: String!, $metadata: String!) {\n    importSamlMetadata(token: $token, metadata: $metadata) {\n      token\n    }\n  }\n": types.ImportSamlMetadataDocument,
    "\n  mutation ApproveSamlEndpoint($token: String!, $ssoUrl: String!, $trustRevision: Int!) {\n    approveSamlEndpoint(token: $token, ssoUrl: $ssoUrl, trustRevision: $trustRevision) {\n      token\n    }\n  }\n": types.ApproveSamlEndpointDocument,
    "\n  mutation ConfirmSamlCertificate($token: String!, $fingerprintSha256: String!, $trustRevision: Int!) {\n    confirmSamlCertificate(token: $token, fingerprintSha256: $fingerprintSha256, trustRevision: $trustRevision) {\n      token\n    }\n  }\n": types.ConfirmSamlCertificateDocument,
    "\n  mutation SetSamlAuthnContexts($token: String!, $authnContexts: [String!]!, $trustRevision: Int!) {\n    setSamlAuthnContexts(token: $token, authnContexts: $authnContexts, trustRevision: $trustRevision) {\n      token\n    }\n  }\n": types.SetSamlAuthnContextsDocument,
    "\n  mutation EnableSamlConnection($token: String!, $trustRevision: Int!) {\n    enableSamlConnection(token: $token, trustRevision: $trustRevision) {\n      token\n    }\n  }\n": types.EnableSamlConnectionDocument,
    "\n  mutation RetireSamlCertificate($token: String!, $fingerprintSha256: String!) {\n    retireSamlCertificate(token: $token, fingerprintSha256: $fingerprintSha256) {\n      token\n    }\n  }\n": types.RetireSamlCertificateDocument,
    "\n  mutation DisableSamlConnection($token: String!) {\n    disableSamlConnection(token: $token) {\n      token\n    }\n  }\n": types.DisableSamlConnectionDocument,
    "\n  mutation AddSamlDomain($token: String!, $domain: String!) {\n    addSamlDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n": types.AddSamlDomainDocument,
    "\n  mutation RemoveSamlDomain($token: String!, $domain: String!) {\n    removeSamlDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n": types.RemoveSamlDomainDocument,
    "\n  mutation DeleteSamlConnection($token: String!) {\n    deleteSamlConnection(token: $token)\n  }\n": types.DeleteSamlConnectionDocument,
    "\n  mutation LinkIdentity($email: String!, $connection: String!, $subject: String!) {\n    linkIdentity(email: $email, connection: $connection, subject: $subject)\n  }\n": types.LinkIdentityDocument,
    "\n  mutation UnlinkIdentity($email: String!, $connection: String!) {\n    unlinkIdentity(email: $email, connection: $connection)\n  }\n": types.UnlinkIdentityDocument,
    "\n  query ScimDirectory($token: String!) {\n    scimDirectory(token: $token) {\n      id\n      tenant\n      endpoint\n      grantsFromScim\n      userCount\n      groupCount\n      createdAt\n      tokens {\n        id\n        createdAt\n        createdBy\n        expiresAt\n        revokedAt\n      }\n    }\n  }\n": types.ScimDirectoryDocument,
    "\n  mutation CreateScimDirectory($token: String!) {\n    createScimDirectory(token: $token) {\n      tenant\n    }\n  }\n": types.CreateScimDirectoryDocument,
    "\n  mutation IssueScimToken($token: String!, $directory: ID!, $expiresInDays: Int!) {\n    issueScimToken(token: $token, directory: $directory, expiresInDays: $expiresInDays) {\n      id\n      value\n    }\n  }\n": types.IssueScimTokenDocument,
    "\n  mutation RevokeScimToken($token: String!, $tokenId: ID!) {\n    revokeScimToken(token: $token, tokenId: $tokenId)\n  }\n": types.RevokeScimTokenDocument,
    "\n  mutation SetScimGrants($token: String!, $directory: ID!, $enabled: Boolean!) {\n    setScimGrants(token: $token, directory: $directory, enabled: $enabled) {\n      tenant\n    }\n  }\n": types.SetScimGrantsDocument,
    "\n  mutation DeleteScimDirectory($token: String!, $directory: ID!, $confirm: String!) {\n    deleteScimDirectory(token: $token, directory: $directory, confirm: $confirm)\n  }\n": types.DeleteScimDirectoryDocument,
    "\n  query OidcRoleMappings($token: String!) {\n    idpConnection(token: $token) {\n      roleMappings {\n        tenant\n        group\n        role\n        fullAuthority\n      }\n    }\n  }\n": types.OidcRoleMappingsDocument,
    "\n  query SamlRoleMappings($token: String!) {\n    samlConnection(token: $token) {\n      roleMappings {\n        tenant\n        group\n        role\n        fullAuthority\n      }\n    }\n  }\n": types.SamlRoleMappingsDocument,
    "\n  mutation SetOidcRoleMappings(\n    $token: String!\n    $tenant: String!\n    $mappings: [IdpRoleMappingInput!]!\n    $expectedMappings: [IdpRoleMappingInput!]!\n    $acknowledgeFullAuthority: Boolean\n  ) {\n    setIdpRoleMappings(\n      connection: $token\n      tenant: $tenant\n      mappings: $mappings\n      expectedMappings: $expectedMappings\n      acknowledgeFullAuthority: $acknowledgeFullAuthority\n    ) {\n      token\n    }\n  }\n": types.SetOidcRoleMappingsDocument,
    "\n  mutation SetSamlRoleMappings(\n    $token: String!\n    $mappings: [IdpRoleMappingInput!]!\n    $expectedMappings: [IdpRoleMappingInput!]!\n    $acknowledgeFullAuthority: Boolean\n  ) {\n    setSamlRoleMappings(\n      token: $token\n      mappings: $mappings\n      expectedMappings: $expectedMappings\n      acknowledgeFullAuthority: $acknowledgeFullAuthority\n    ) {\n      token\n    }\n  }\n": types.SetSamlRoleMappingsDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Identities {\n    identities {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      # Whether the identity has two-factor authentication on (a password sign-in asks for a code).\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').IdentitiesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  fragment AdminTenantListFields on AdminTenant {\n    id\n    token\n    name\n    enabled\n    # The deletion lifecycle. Deleting a tenant does not remove it on the spot: the\n    # row survives while its data is reclaimed across every functional area, holding\n    # its token so nothing can be created at it in the meantime — every area stores\n    # that tenant's rows under the token, and a tenant created at it too early would\n    # inherit them. The row (and the token) go once the reclamation finishes.\n    purgeState\n    purgeEpoch\n    # Whether the tenant's people must sign in through single sign-on.\n    ssoEnforced\n    # The tenant's own second-factor requirement, and whether its tier requires one (which\n    # no tenant setting can turn off).\n    mfaRequired\n    mfaRequiredByTier\n    tier {\n      token\n      name\n      color\n    }\n    config\n    ingestReadingsPerSecond\n    ingestBurst\n    outboundCallsPerSecond\n    outboundBurst\n    aiExternalEnabled\n    aiInferenceRequestsPerMinute\n    aiInferenceBurst\n    provisioningRegistrationsPerSecond\n    provisioningBurst\n    # 🔴 Selected so the edit form can SHOW them — and, because TenantForm restates\n    # every field it renders on every save, so it can carry them over rather than\n    # sending a null for a value it never read.\n    #\n    # This used to be the only thing standing between an unrelated edit and an erased\n    # ceiling: updateTenant was a full replace, so a field this query did not read back\n    # was a field the next save silently cleared. It was first written here for\n    # heldCommandCeiling with shedPriority left out for a release, which is exactly the\n    # failure it describes. The server now leaves an omitted field alone, so the\n    # failure mode is bounded to the fields the form does render — but a form that\n    # renders a field it cannot read back still shows a blank and then clears it, so\n    # every override above stays selected.\n    heldCommandCeiling\n    shedPriority\n    geoFencePositionCeiling\n    geoFenceCeiling\n    geoFencePositionBudget\n    # What the tenant is ACTUALLY metered at, with the provenance that makes it\n    # readable as tier + delta (ADR-065 decision 7). Resolved server-side by the\n    # same cascade the data plane reads its ceilings through — deliberately not\n    # recomputed here from the fields above, which would be a second implementation\n    # that eventually tells an operator something the platform does not do.\n    #\n    # Selected only on this query, not on the tenant-returning mutations: the one\n    # screen that renders it reads through listTenants and reloads after a write.\n    effectiveSettings {\n      dimension {\n        name\n        label\n        rateUnit\n      }\n      rate {\n        source\n        value\n        tier\n        override\n      }\n      burst {\n        source\n        value\n        tier\n        override\n      }\n    }\n    effectiveScalarSettings {\n      key\n      label\n      source\n      value\n      tier\n      override\n    }\n    createdAt\n    updatedAt\n  }\n"): typeof import('./graphql').AdminTenantListFieldsFragmentDoc;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Tenants {\n    tenants {\n      ...AdminTenantListFields\n      revision\n    }\n  }\n"): typeof import('./graphql').TenantsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TenantsWithoutRevision {\n    tenants {\n      ...AdminTenantListFields\n    }\n  }\n"): typeof import('./graphql').TenantsWithoutRevisionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GovernanceDimensions {\n    governanceDimensions {\n      name\n      label\n      rateField\n      burstField\n      rateUnit\n    }\n  }\n"): typeof import('./graphql').GovernanceDimensionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TenantTiers {\n    tenantTiers {\n      id\n      token\n      name\n      description\n      color\n      displayOrder\n    }\n  }\n"): typeof import('./graphql').TenantTiersDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  fragment AdminTenantTierDetailFields on AdminTenantTier {\n    id\n    token\n    name\n    description\n    config\n    color\n    displayOrder\n    tenantCount\n    createdAt\n    updatedAt\n  }\n"): typeof import('./graphql').AdminTenantTierDetailFieldsFragmentDoc;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TenantTierCatalog {\n    tenantTiers {\n      ...AdminTenantTierDetailFields\n      revision\n    }\n  }\n"): typeof import('./graphql').TenantTierCatalogDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TenantTierCatalogWithoutRevision {\n    tenantTiers {\n      ...AdminTenantTierDetailFields\n    }\n  }\n"): typeof import('./graphql').TenantTierCatalogWithoutRevisionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateTenantTier($request: AdminTenantTierCreateRequest!) {\n    createTenantTier(request: $request) {\n      ...AdminTenantTierDetailFields\n      revision\n    }\n  }\n"): typeof import('./graphql').CreateTenantTierDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateTenantTierWithoutRevision($request: AdminTenantTierCreateRequest!) {\n    createTenantTier(request: $request) {\n      ...AdminTenantTierDetailFields\n    }\n  }\n"): typeof import('./graphql').CreateTenantTierWithoutRevisionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateTenantTier($token: String!, $request: AdminTenantTierUpdateRequest!) {\n    updateTenantTier(token: $token, request: $request) {\n      ...AdminTenantTierDetailFields\n      revision\n    }\n  }\n"): typeof import('./graphql').UpdateTenantTierDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateTenantTierWithoutRevision($token: String!, $request: AdminTenantTierUpdateRequest!) {\n    updateTenantTier(token: $token, request: $request) {\n      ...AdminTenantTierDetailFields\n    }\n  }\n"): typeof import('./graphql').UpdateTenantTierWithoutRevisionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteTenantTier($token: String!) {\n    deleteTenantTier(token: $token)\n  }\n"): typeof import('./graphql').DeleteTenantTierDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TierColorPalette {\n    tierColorPalette {\n      colors\n    }\n  }\n"): typeof import('./graphql').TierColorPaletteDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ReorderTenantTiers($orderedTokens: [String!]!, $expectedOrder: [String!]!) {\n    reorderTenantTiers(orderedTokens: $orderedTokens, expectedOrder: $expectedOrder) {\n      id\n      token\n      displayOrder\n    }\n  }\n"): typeof import('./graphql').ReorderTenantTiersDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ReorderTenantTiersWithoutExpectedOrder($orderedTokens: [String!]!) {\n    reorderTenantTiers(orderedTokens: $orderedTokens) {\n      id\n      token\n      displayOrder\n    }\n  }\n"): typeof import('./graphql').ReorderTenantTiersWithoutExpectedOrderDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Roles($scope: String) {\n    roles(scope: $scope) {\n      id\n      scope\n      token\n      name\n      description\n      authorities\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').RolesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AdminAuditEvents($criteria: AdminAuditEventSearchCriteria!) {\n    auditEvents(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        category\n        tenant\n        actor\n        operation\n        tableName\n        entityPk\n        entityLabel\n        rowsAffected\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').AdminAuditEventsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Authorities($scope: String) {\n    authorities(scope: $scope)\n  }\n"): typeof import('./graphql').AuthoritiesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateIdentity($request: AdminIdentityCreateRequest!) {\n    createIdentity(request: $request) {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').CreateIdentityDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetIdentityEnabled($email: String!, $enabled: Boolean!) {\n    setIdentityEnabled(email: $email, enabled: $enabled) {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').SetIdentityEnabledDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetSystemRoles($email: String!, $roleTokens: [String!]!) {\n    setSystemRoles(email: $email, roleTokens: $roleTokens) {\n      id\n      email\n      firstName\n      lastName\n      enabled\n      systemRoles\n      mfaEnabled\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').SetSystemRolesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetPassword($email: String!, $password: String!) {\n    setPassword(email: $email, password: $password) {\n      id\n      email\n      enabled\n    }\n  }\n"): typeof import('./graphql').SetPasswordDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteIdentity($email: String!) {\n    deleteIdentity(email: $email)\n  }\n"): typeof import('./graphql').DeleteIdentityDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AddMembership($email: String!, $tenant: String!, $roleTokens: [String!]!) {\n    addMembership(email: $email, tenant: $tenant, roleTokens: $roleTokens) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n"): typeof import('./graphql').AddMembershipDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetMembershipRoles($email: String!, $tenant: String!, $roleTokens: [String!]!) {\n    setMembershipRoles(email: $email, tenant: $tenant, roleTokens: $roleTokens) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n"): typeof import('./graphql').SetMembershipRolesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetMembershipEnabled($email: String!, $tenant: String!, $enabled: Boolean!) {\n    setMembershipEnabled(email: $email, tenant: $tenant, enabled: $enabled) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n"): typeof import('./graphql').SetMembershipEnabledDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RemoveMembership($email: String!, $tenant: String!) {\n    removeMembership(email: $email, tenant: $tenant) {\n      id\n      email\n      memberships {\n        tenant\n        enabled\n        roles\n      }\n    }\n  }\n"): typeof import('./graphql').RemoveMembershipDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateRole($request: AdminRoleCreateRequest!) {\n    createRole(request: $request) {\n      id\n      scope\n      token\n      name\n      description\n      authorities\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').CreateRoleDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateRole($scope: String!, $token: String!, $request: AdminRoleUpdateRequest!) {\n    updateRole(scope: $scope, token: $token, request: $request) {\n      id\n      scope\n      token\n      name\n      description\n      authorities\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').UpdateRoleDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteRole($scope: String!, $token: String!) {\n    deleteRole(scope: $scope, token: $token)\n  }\n"): typeof import('./graphql').DeleteRoleDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  fragment AdminTenantRecordFields on AdminTenant {\n    id\n    token\n    name\n    enabled\n    tier {\n      token\n      name\n      color\n    }\n    config\n    ingestReadingsPerSecond\n    ingestBurst\n    outboundCallsPerSecond\n    outboundBurst\n    aiExternalEnabled\n    aiInferenceRequestsPerMinute\n    aiInferenceBurst\n    provisioningRegistrationsPerSecond\n    provisioningBurst\n    heldCommandCeiling\n    shedPriority\n    geoFencePositionCeiling\n    geoFenceCeiling\n    geoFencePositionBudget\n    createdAt\n    updatedAt\n  }\n"): typeof import('./graphql').AdminTenantRecordFieldsFragmentDoc;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateTenant($request: AdminTenantCreateRequest!) {\n    createTenant(request: $request) {\n      ...AdminTenantRecordFields\n      revision\n    }\n  }\n"): typeof import('./graphql').CreateTenantDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateTenantWithoutRevision($request: AdminTenantCreateRequest!) {\n    createTenant(request: $request) {\n      ...AdminTenantRecordFields\n    }\n  }\n"): typeof import('./graphql').CreateTenantWithoutRevisionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateTenant($token: String!, $request: AdminTenantUpdateRequest!) {\n    updateTenant(token: $token, request: $request) {\n      ...AdminTenantRecordFields\n      revision\n    }\n  }\n"): typeof import('./graphql').UpdateTenantDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateTenantWithoutRevision($token: String!, $request: AdminTenantUpdateRequest!) {\n    updateTenant(token: $token, request: $request) {\n      ...AdminTenantRecordFields\n    }\n  }\n"): typeof import('./graphql').UpdateTenantWithoutRevisionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetTenantEnabled($token: String!, $enabled: Boolean!) {\n    setTenantEnabled(token: $token, enabled: $enabled) {\n      ...AdminTenantRecordFields\n      revision\n    }\n  }\n"): typeof import('./graphql').SetTenantEnabledDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetTenantEnabledWithoutRevision($token: String!, $enabled: Boolean!) {\n    setTenantEnabled(token: $token, enabled: $enabled) {\n      ...AdminTenantRecordFields\n    }\n  }\n"): typeof import('./graphql').SetTenantEnabledWithoutRevisionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetTenantSsoEnforced($tenant: String!, $enforced: Boolean!) {\n    setTenantSsoEnforced(tenant: $tenant, enforced: $enforced) {\n      token\n      ssoEnforced\n    }\n  }\n"): typeof import('./graphql').SetTenantSsoEnforcedDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetTenantMfaRequired($tenant: String!, $required: Boolean!) {\n    setTenantMfaRequired(tenant: $tenant, required: $required) {\n      token\n      mfaRequired\n      mfaRequiredByTier\n    }\n  }\n"): typeof import('./graphql').SetTenantMfaRequiredDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ResetIdentityMfa($email: String!, $newPassword: String) {\n    resetIdentityMfa(email: $email, newPassword: $newPassword) {\n      id\n      email\n      mfaEnabled\n    }\n  }\n"): typeof import('./graphql').ResetIdentityMfaDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteTenant($token: String!) {\n    deleteTenant(token: $token)\n  }\n"): typeof import('./graphql').DeleteTenantDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TenantDeletion($token: String!, $epoch: String) {\n    tenantDeletion(token: $token, epoch: $epoch) {\n      token\n      epoch\n      completedAt\n      rowsErased\n      awaiting\n      elapsesAt\n      blockedBy\n      stores {\n        store\n        complete\n        rowsErased\n        retaining\n        lastError\n        note\n        attemptedAt\n        cleanSince\n      }\n    }\n  }\n"): typeof import('./graphql').TenantDeletionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TenantDeletions($criteria: TenantDeletionSearchCriteria!) {\n    tenantDeletions(criteria: $criteria) {\n      results {\n        token\n        epoch\n        retainedAuditTenant\n        completedAt\n        rowsErased\n        awaiting\n        elapsesAt\n        blockedBy\n        stores {\n          store\n          complete\n          rowsErased\n          retaining\n          lastError\n          note\n          attemptedAt\n          cleanSince\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').TenantDeletionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AdminFunctionalAreas {\n    functionalAreas\n  }\n"): typeof import('./graphql').AdminFunctionalAreasDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query IdpConnections {\n    idpConnections {\n      token\n      name\n      kind\n      enabled\n      issuer\n      hasSecret\n      tenants\n      domains {\n        domain\n      }\n      discovery {\n        approved\n        fingerprint\n      }\n    }\n  }\n"): typeof import('./graphql').IdpConnectionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query IdpConnection($token: String!) {\n    idpConnection(token: $token) {\n      token\n      name\n      kind\n      enabled\n      issuer\n      clientId\n      hasSecret\n      scopes\n      emailClaim\n      requiredClaims {\n        name\n        value\n      }\n      requiredAmr\n      domains {\n        domain\n        verifiedAt\n        verifiedBy\n      }\n      tenants\n      callbackUrl\n      providerSignOut\n      signOutReturnUrls\n      caCertificates {\n        fingerprintSha256\n        subject\n        issuer\n        notBefore\n        notAfter\n        isCa\n      }\n      discovery {\n        authorizationEndpoint\n        tokenEndpoint\n        jwksUri\n        endSessionEndpoint\n        fetchedAt\n        fingerprint\n        approved\n        approvedBy\n        approvedAt\n      }\n      createdAt\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').IdpConnectionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SsoLinkRequests {\n    ssoLinkRequests {\n      id\n      connection\n      subject\n      email\n      createdAt\n      identityExists\n      subjectChanged\n      manualMemberships\n    }\n  }\n"): typeof import('./graphql').SsoLinkRequestsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateIdpConnection($request: IdpConnectionCreateRequest!) {\n    createIdpConnection(request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').CreateIdpConnectionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateIdpConnection($token: String!, $request: IdpConnectionUpdateRequest!) {\n    updateIdpConnection(token: $token, request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').UpdateIdpConnectionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetIdpRequiredClaims($token: String!, $claims: [IdpClaimRequirementInput!]!) {\n    setIdpRequiredClaims(token: $token, claims: $claims) {\n      token\n    }\n  }\n"): typeof import('./graphql').SetIdpRequiredClaimsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteIdpConnection($token: String!) {\n    deleteIdpConnection(token: $token)\n  }\n"): typeof import('./graphql').DeleteIdpConnectionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetIdpConnectionSecret($token: String!, $secret: String!) {\n    setIdpConnectionSecret(token: $token, secret: $secret) {\n      token\n    }\n  }\n"): typeof import('./graphql').SetIdpConnectionSecretDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetIdpCaBundle($token: String!, $caBundle: String!) {\n    setIdpCaBundle(token: $token, caBundle: $caBundle) {\n      token\n    }\n  }\n"): typeof import('./graphql').SetIdpCaBundleDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetIdpConnectionTenants($token: String!, $tenants: [String!]!) {\n    setIdpConnectionTenants(token: $token, tenants: $tenants) {\n      token\n    }\n  }\n"): typeof import('./graphql').SetIdpConnectionTenantsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AddIdpDomain($token: String!, $domain: String!) {\n    addIdpDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n"): typeof import('./graphql').AddIdpDomainDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RemoveIdpDomain($token: String!, $domain: String!) {\n    removeIdpDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n"): typeof import('./graphql').RemoveIdpDomainDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RefreshIdpDiscovery($token: String!) {\n    refreshIdpDiscovery(token: $token) {\n      token\n    }\n  }\n"): typeof import('./graphql').RefreshIdpDiscoveryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveIdpDiscovery($token: String!, $fingerprint: String!) {\n    approveIdpDiscovery(token: $token, fingerprint: $fingerprint) {\n      token\n    }\n  }\n"): typeof import('./graphql').ApproveIdpDiscoveryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveSsoLinkRequest($id: ID!, $membershipDisposition: String) {\n    approveSsoLinkRequest(id: $id, membershipDisposition: $membershipDisposition)\n  }\n"): typeof import('./graphql').ApproveSsoLinkRequestDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RejectSsoLinkRequest($id: ID!) {\n    rejectSsoLinkRequest(id: $id)\n  }\n"): typeof import('./graphql').RejectSsoLinkRequestDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SsoPreviews {\n    ssoPreviews {\n      saml\n      scim\n    }\n  }\n"): typeof import('./graphql').SsoPreviewsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SamlConnections {\n    samlConnections {\n      token\n      name\n      tenant\n      entityId\n      enabled\n      domains {\n        domain\n      }\n    }\n  }\n"): typeof import('./graphql').SamlConnectionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SamlConnection($token: String!) {\n    samlConnection(token: $token) {\n      token\n      name\n      tenant\n      entityId\n      ssoUrl\n      ssoUrlApprovedBy\n      ssoUrlApprovedAt\n      pendingSsoUrl\n      trustRevision\n      enabled\n      authnContexts\n      domains {\n        domain\n        verifiedAt\n        verifiedBy\n      }\n      certificates {\n        fingerprintSha256\n        subject\n        notBefore\n        notAfter\n        state\n        trusted\n        stagedBy\n        stagedAt\n        confirmedBy\n        confirmedAt\n        retiredBy\n        retiredAt\n      }\n    }\n  }\n"): typeof import('./graphql').SamlConnectionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SamlServiceProvider($token: String!) {\n    samlServiceProvider(token: $token) {\n      entityId\n      acsUrl\n      metadata\n    }\n  }\n"): typeof import('./graphql').SamlServiceProviderDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateSamlConnection($request: SamlConnectionCreateRequest!) {\n    createSamlConnection(request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').CreateSamlConnectionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ImportSamlMetadata($token: String!, $metadata: String!) {\n    importSamlMetadata(token: $token, metadata: $metadata) {\n      token\n    }\n  }\n"): typeof import('./graphql').ImportSamlMetadataDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveSamlEndpoint($token: String!, $ssoUrl: String!, $trustRevision: Int!) {\n    approveSamlEndpoint(token: $token, ssoUrl: $ssoUrl, trustRevision: $trustRevision) {\n      token\n    }\n  }\n"): typeof import('./graphql').ApproveSamlEndpointDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ConfirmSamlCertificate($token: String!, $fingerprintSha256: String!, $trustRevision: Int!) {\n    confirmSamlCertificate(token: $token, fingerprintSha256: $fingerprintSha256, trustRevision: $trustRevision) {\n      token\n    }\n  }\n"): typeof import('./graphql').ConfirmSamlCertificateDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetSamlAuthnContexts($token: String!, $authnContexts: [String!]!, $trustRevision: Int!) {\n    setSamlAuthnContexts(token: $token, authnContexts: $authnContexts, trustRevision: $trustRevision) {\n      token\n    }\n  }\n"): typeof import('./graphql').SetSamlAuthnContextsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation EnableSamlConnection($token: String!, $trustRevision: Int!) {\n    enableSamlConnection(token: $token, trustRevision: $trustRevision) {\n      token\n    }\n  }\n"): typeof import('./graphql').EnableSamlConnectionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RetireSamlCertificate($token: String!, $fingerprintSha256: String!) {\n    retireSamlCertificate(token: $token, fingerprintSha256: $fingerprintSha256) {\n      token\n    }\n  }\n"): typeof import('./graphql').RetireSamlCertificateDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DisableSamlConnection($token: String!) {\n    disableSamlConnection(token: $token) {\n      token\n    }\n  }\n"): typeof import('./graphql').DisableSamlConnectionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AddSamlDomain($token: String!, $domain: String!) {\n    addSamlDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n"): typeof import('./graphql').AddSamlDomainDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RemoveSamlDomain($token: String!, $domain: String!) {\n    removeSamlDomain(token: $token, domain: $domain) {\n      token\n    }\n  }\n"): typeof import('./graphql').RemoveSamlDomainDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteSamlConnection($token: String!) {\n    deleteSamlConnection(token: $token)\n  }\n"): typeof import('./graphql').DeleteSamlConnectionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation LinkIdentity($email: String!, $connection: String!, $subject: String!) {\n    linkIdentity(email: $email, connection: $connection, subject: $subject)\n  }\n"): typeof import('./graphql').LinkIdentityDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UnlinkIdentity($email: String!, $connection: String!) {\n    unlinkIdentity(email: $email, connection: $connection)\n  }\n"): typeof import('./graphql').UnlinkIdentityDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ScimDirectory($token: String!) {\n    scimDirectory(token: $token) {\n      id\n      tenant\n      endpoint\n      grantsFromScim\n      userCount\n      groupCount\n      createdAt\n      tokens {\n        id\n        createdAt\n        createdBy\n        expiresAt\n        revokedAt\n      }\n    }\n  }\n"): typeof import('./graphql').ScimDirectoryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateScimDirectory($token: String!) {\n    createScimDirectory(token: $token) {\n      tenant\n    }\n  }\n"): typeof import('./graphql').CreateScimDirectoryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation IssueScimToken($token: String!, $directory: ID!, $expiresInDays: Int!) {\n    issueScimToken(token: $token, directory: $directory, expiresInDays: $expiresInDays) {\n      id\n      value\n    }\n  }\n"): typeof import('./graphql').IssueScimTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RevokeScimToken($token: String!, $tokenId: ID!) {\n    revokeScimToken(token: $token, tokenId: $tokenId)\n  }\n"): typeof import('./graphql').RevokeScimTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetScimGrants($token: String!, $directory: ID!, $enabled: Boolean!) {\n    setScimGrants(token: $token, directory: $directory, enabled: $enabled) {\n      tenant\n    }\n  }\n"): typeof import('./graphql').SetScimGrantsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteScimDirectory($token: String!, $directory: ID!, $confirm: String!) {\n    deleteScimDirectory(token: $token, directory: $directory, confirm: $confirm)\n  }\n"): typeof import('./graphql').DeleteScimDirectoryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query OidcRoleMappings($token: String!) {\n    idpConnection(token: $token) {\n      roleMappings {\n        tenant\n        group\n        role\n        fullAuthority\n      }\n    }\n  }\n"): typeof import('./graphql').OidcRoleMappingsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SamlRoleMappings($token: String!) {\n    samlConnection(token: $token) {\n      roleMappings {\n        tenant\n        group\n        role\n        fullAuthority\n      }\n    }\n  }\n"): typeof import('./graphql').SamlRoleMappingsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetOidcRoleMappings(\n    $token: String!\n    $tenant: String!\n    $mappings: [IdpRoleMappingInput!]!\n    $expectedMappings: [IdpRoleMappingInput!]!\n    $acknowledgeFullAuthority: Boolean\n  ) {\n    setIdpRoleMappings(\n      connection: $token\n      tenant: $tenant\n      mappings: $mappings\n      expectedMappings: $expectedMappings\n      acknowledgeFullAuthority: $acknowledgeFullAuthority\n    ) {\n      token\n    }\n  }\n"): typeof import('./graphql').SetOidcRoleMappingsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetSamlRoleMappings(\n    $token: String!\n    $mappings: [IdpRoleMappingInput!]!\n    $expectedMappings: [IdpRoleMappingInput!]!\n    $acknowledgeFullAuthority: Boolean\n  ) {\n    setSamlRoleMappings(\n      token: $token\n      mappings: $mappings\n      expectedMappings: $expectedMappings\n      acknowledgeFullAuthority: $acknowledgeFullAuthority\n    ) {\n      token\n    }\n  }\n"): typeof import('./graphql').SetSamlRoleMappingsDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
