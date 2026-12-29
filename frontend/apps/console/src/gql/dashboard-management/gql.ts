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
    "\n  query Dashboards($criteria: DashboardSearchCriteria!) {\n    dashboards(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        createdAt\n        updatedAt\n        publishedVersion\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.DashboardsDocument,
    "\n  fragment DashboardShareLinkMetadata on DashboardShareLink {\n    id\n    customerToken\n    version\n    createdAt\n    expiresAt\n    revokedAt\n  }\n": typeof types.DashboardShareLinkMetadataFragmentDoc,
    "\n  query ListDashboardShareLinks($token: String!, $offset: Int!) {\n    dashboardShareLinks(token: $token, offset: $offset) {\n      ...DashboardShareLinkMetadata\n    }\n  }\n": typeof types.ListDashboardShareLinksDocument,
    "\n  mutation IssueDashboardShareLink($input: DashboardShareLinkInput!) {\n    createDashboardShareLink(input: $input) {\n      link { ...DashboardShareLinkMetadata }\n      credential\n    }\n  }\n": typeof types.IssueDashboardShareLinkDocument,
    "\n  mutation RevokeDashboardShareLink($id: ID!) {\n    revokeDashboardShareLink(id: $id) {\n      ...DashboardShareLinkMetadata\n    }\n  }\n": typeof types.RevokeDashboardShareLinkDocument,
    "\n  query Dashboard($token: String!) {\n    dashboard(token: $token) {\n      id\n      token\n      name\n      description\n      definition\n      updatedAt\n      publishedVersion\n    }\n  }\n": typeof types.DashboardDocument,
    "\n  query DashboardPublishedVersion($token: String!) {\n    dashboard(token: $token) {\n      publishedVersion\n    }\n  }\n": typeof types.DashboardPublishedVersionDocument,
    "\n  query PublishedDashboard($token: String!) {\n    publishedDashboard(token: $token) {\n      id\n      token\n      name\n      description\n      version\n      publishedAt\n      definition\n    }\n  }\n": typeof types.PublishedDashboardDocument,
    "\n  query PublishedDashboardWithoutId($token: String!) {\n    publishedDashboard(token: $token) {\n      token\n      name\n      description\n      version\n      publishedAt\n      definition\n    }\n  }\n": typeof types.PublishedDashboardWithoutIdDocument,
    "\n  mutation CreateDashboard($request: DashboardCreateRequest!) {\n    createDashboard(request: $request) {\n      token\n    }\n  }\n": typeof types.CreateDashboardDocument,
    "\n  mutation UpdateDashboard(\n    $token: String!\n    $request: DashboardUpdateRequest!\n    $expectedUpdatedAt: String\n  ) {\n    updateDashboard(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      token\n      name\n      updatedAt\n      definition\n    }\n  }\n": typeof types.UpdateDashboardDocument,
    "\n  mutation UpdateDashboardWithClearSettings(\n    $token: String!\n    $request: DashboardUpdateRequest!\n    $expectedUpdatedAt: String\n    $clearSettings: [DashboardSetting!]\n  ) {\n    updateDashboard(\n      token: $token\n      request: $request\n      expectedUpdatedAt: $expectedUpdatedAt\n      clearSettings: $clearSettings\n    ) {\n      token\n      name\n      updatedAt\n      definition\n    }\n  }\n": typeof types.UpdateDashboardWithClearSettingsDocument,
    "\n  query DashboardVersions($token: String!, $limit: Int) {\n    dashboardVersions(token: $token, limit: $limit) {\n      version\n      label\n      description\n      publishedAt\n      publishedBy\n    }\n  }\n": typeof types.DashboardVersionsDocument,
    "\n  query DashboardVersionDefinition($token: String!, $version: Int!) {\n    dashboardVersion(token: $token, version: $version) {\n      definition\n    }\n  }\n": typeof types.DashboardVersionDefinitionDocument,
    "\n  mutation PublishDashboard(\n    $token: String!\n    $label: String\n    $description: String\n    $expectedUpdatedAt: String\n  ) {\n    publishDashboard(\n      token: $token\n      label: $label\n      description: $description\n      expectedUpdatedAt: $expectedUpdatedAt\n    ) {\n      version {\n        version\n      }\n      dashboard {\n        updatedAt\n      }\n    }\n  }\n": typeof types.PublishDashboardDocument,
    "\n  mutation ActivateDashboardVersion($token: String!, $version: Int!) {\n    activateDashboardVersion(token: $token, version: $version) {\n      publishedVersion\n    }\n  }\n": typeof types.ActivateDashboardVersionDocument,
    "\n  mutation RollbackDashboard($token: String!, $version: Int!, $expectedUpdatedAt: String) {\n    rollbackDashboard(token: $token, version: $version, expectedUpdatedAt: $expectedUpdatedAt) {\n      definition\n      updatedAt\n    }\n  }\n": typeof types.RollbackDashboardDocument,
    "\n  mutation DeleteDashboard($token: String!) {\n    deleteDashboard(token: $token)\n  }\n": typeof types.DeleteDashboardDocument,
    "\n  query DashboardSharing($token: String!) {\n    dashboard(token: $token) {\n      publishedVersion\n      token\n      sharedWith {\n        kind\n        token\n      }\n    }\n  }\n": typeof types.DashboardSharingDocument,
    "\n  mutation ShareDashboard($token: String!, $anchors: [ScopeAnchorInput!]!) {\n    shareDashboard(token: $token, anchors: $anchors) {\n      token\n      sharedWith {\n        kind\n        token\n      }\n    }\n  }\n": typeof types.ShareDashboardDocument,
};
const documents: Documents = {
    "\n  query Dashboards($criteria: DashboardSearchCriteria!) {\n    dashboards(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        createdAt\n        updatedAt\n        publishedVersion\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.DashboardsDocument,
    "\n  fragment DashboardShareLinkMetadata on DashboardShareLink {\n    id\n    customerToken\n    version\n    createdAt\n    expiresAt\n    revokedAt\n  }\n": types.DashboardShareLinkMetadataFragmentDoc,
    "\n  query ListDashboardShareLinks($token: String!, $offset: Int!) {\n    dashboardShareLinks(token: $token, offset: $offset) {\n      ...DashboardShareLinkMetadata\n    }\n  }\n": types.ListDashboardShareLinksDocument,
    "\n  mutation IssueDashboardShareLink($input: DashboardShareLinkInput!) {\n    createDashboardShareLink(input: $input) {\n      link { ...DashboardShareLinkMetadata }\n      credential\n    }\n  }\n": types.IssueDashboardShareLinkDocument,
    "\n  mutation RevokeDashboardShareLink($id: ID!) {\n    revokeDashboardShareLink(id: $id) {\n      ...DashboardShareLinkMetadata\n    }\n  }\n": types.RevokeDashboardShareLinkDocument,
    "\n  query Dashboard($token: String!) {\n    dashboard(token: $token) {\n      id\n      token\n      name\n      description\n      definition\n      updatedAt\n      publishedVersion\n    }\n  }\n": types.DashboardDocument,
    "\n  query DashboardPublishedVersion($token: String!) {\n    dashboard(token: $token) {\n      publishedVersion\n    }\n  }\n": types.DashboardPublishedVersionDocument,
    "\n  query PublishedDashboard($token: String!) {\n    publishedDashboard(token: $token) {\n      id\n      token\n      name\n      description\n      version\n      publishedAt\n      definition\n    }\n  }\n": types.PublishedDashboardDocument,
    "\n  query PublishedDashboardWithoutId($token: String!) {\n    publishedDashboard(token: $token) {\n      token\n      name\n      description\n      version\n      publishedAt\n      definition\n    }\n  }\n": types.PublishedDashboardWithoutIdDocument,
    "\n  mutation CreateDashboard($request: DashboardCreateRequest!) {\n    createDashboard(request: $request) {\n      token\n    }\n  }\n": types.CreateDashboardDocument,
    "\n  mutation UpdateDashboard(\n    $token: String!\n    $request: DashboardUpdateRequest!\n    $expectedUpdatedAt: String\n  ) {\n    updateDashboard(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      token\n      name\n      updatedAt\n      definition\n    }\n  }\n": types.UpdateDashboardDocument,
    "\n  mutation UpdateDashboardWithClearSettings(\n    $token: String!\n    $request: DashboardUpdateRequest!\n    $expectedUpdatedAt: String\n    $clearSettings: [DashboardSetting!]\n  ) {\n    updateDashboard(\n      token: $token\n      request: $request\n      expectedUpdatedAt: $expectedUpdatedAt\n      clearSettings: $clearSettings\n    ) {\n      token\n      name\n      updatedAt\n      definition\n    }\n  }\n": types.UpdateDashboardWithClearSettingsDocument,
    "\n  query DashboardVersions($token: String!, $limit: Int) {\n    dashboardVersions(token: $token, limit: $limit) {\n      version\n      label\n      description\n      publishedAt\n      publishedBy\n    }\n  }\n": types.DashboardVersionsDocument,
    "\n  query DashboardVersionDefinition($token: String!, $version: Int!) {\n    dashboardVersion(token: $token, version: $version) {\n      definition\n    }\n  }\n": types.DashboardVersionDefinitionDocument,
    "\n  mutation PublishDashboard(\n    $token: String!\n    $label: String\n    $description: String\n    $expectedUpdatedAt: String\n  ) {\n    publishDashboard(\n      token: $token\n      label: $label\n      description: $description\n      expectedUpdatedAt: $expectedUpdatedAt\n    ) {\n      version {\n        version\n      }\n      dashboard {\n        updatedAt\n      }\n    }\n  }\n": types.PublishDashboardDocument,
    "\n  mutation ActivateDashboardVersion($token: String!, $version: Int!) {\n    activateDashboardVersion(token: $token, version: $version) {\n      publishedVersion\n    }\n  }\n": types.ActivateDashboardVersionDocument,
    "\n  mutation RollbackDashboard($token: String!, $version: Int!, $expectedUpdatedAt: String) {\n    rollbackDashboard(token: $token, version: $version, expectedUpdatedAt: $expectedUpdatedAt) {\n      definition\n      updatedAt\n    }\n  }\n": types.RollbackDashboardDocument,
    "\n  mutation DeleteDashboard($token: String!) {\n    deleteDashboard(token: $token)\n  }\n": types.DeleteDashboardDocument,
    "\n  query DashboardSharing($token: String!) {\n    dashboard(token: $token) {\n      publishedVersion\n      token\n      sharedWith {\n        kind\n        token\n      }\n    }\n  }\n": types.DashboardSharingDocument,
    "\n  mutation ShareDashboard($token: String!, $anchors: [ScopeAnchorInput!]!) {\n    shareDashboard(token: $token, anchors: $anchors) {\n      token\n      sharedWith {\n        kind\n        token\n      }\n    }\n  }\n": types.ShareDashboardDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Dashboards($criteria: DashboardSearchCriteria!) {\n    dashboards(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        createdAt\n        updatedAt\n        publishedVersion\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').DashboardsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  fragment DashboardShareLinkMetadata on DashboardShareLink {\n    id\n    customerToken\n    version\n    createdAt\n    expiresAt\n    revokedAt\n  }\n"): typeof import('./graphql').DashboardShareLinkMetadataFragmentDoc;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ListDashboardShareLinks($token: String!, $offset: Int!) {\n    dashboardShareLinks(token: $token, offset: $offset) {\n      ...DashboardShareLinkMetadata\n    }\n  }\n"): typeof import('./graphql').ListDashboardShareLinksDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation IssueDashboardShareLink($input: DashboardShareLinkInput!) {\n    createDashboardShareLink(input: $input) {\n      link { ...DashboardShareLinkMetadata }\n      credential\n    }\n  }\n"): typeof import('./graphql').IssueDashboardShareLinkDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RevokeDashboardShareLink($id: ID!) {\n    revokeDashboardShareLink(id: $id) {\n      ...DashboardShareLinkMetadata\n    }\n  }\n"): typeof import('./graphql').RevokeDashboardShareLinkDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Dashboard($token: String!) {\n    dashboard(token: $token) {\n      id\n      token\n      name\n      description\n      definition\n      updatedAt\n      publishedVersion\n    }\n  }\n"): typeof import('./graphql').DashboardDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DashboardPublishedVersion($token: String!) {\n    dashboard(token: $token) {\n      publishedVersion\n    }\n  }\n"): typeof import('./graphql').DashboardPublishedVersionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PublishedDashboard($token: String!) {\n    publishedDashboard(token: $token) {\n      id\n      token\n      name\n      description\n      version\n      publishedAt\n      definition\n    }\n  }\n"): typeof import('./graphql').PublishedDashboardDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PublishedDashboardWithoutId($token: String!) {\n    publishedDashboard(token: $token) {\n      token\n      name\n      description\n      version\n      publishedAt\n      definition\n    }\n  }\n"): typeof import('./graphql').PublishedDashboardWithoutIdDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateDashboard($request: DashboardCreateRequest!) {\n    createDashboard(request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').CreateDashboardDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateDashboard(\n    $token: String!\n    $request: DashboardUpdateRequest!\n    $expectedUpdatedAt: String\n  ) {\n    updateDashboard(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      token\n      name\n      updatedAt\n      definition\n    }\n  }\n"): typeof import('./graphql').UpdateDashboardDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateDashboardWithClearSettings(\n    $token: String!\n    $request: DashboardUpdateRequest!\n    $expectedUpdatedAt: String\n    $clearSettings: [DashboardSetting!]\n  ) {\n    updateDashboard(\n      token: $token\n      request: $request\n      expectedUpdatedAt: $expectedUpdatedAt\n      clearSettings: $clearSettings\n    ) {\n      token\n      name\n      updatedAt\n      definition\n    }\n  }\n"): typeof import('./graphql').UpdateDashboardWithClearSettingsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DashboardVersions($token: String!, $limit: Int) {\n    dashboardVersions(token: $token, limit: $limit) {\n      version\n      label\n      description\n      publishedAt\n      publishedBy\n    }\n  }\n"): typeof import('./graphql').DashboardVersionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DashboardVersionDefinition($token: String!, $version: Int!) {\n    dashboardVersion(token: $token, version: $version) {\n      definition\n    }\n  }\n"): typeof import('./graphql').DashboardVersionDefinitionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PublishDashboard(\n    $token: String!\n    $label: String\n    $description: String\n    $expectedUpdatedAt: String\n  ) {\n    publishDashboard(\n      token: $token\n      label: $label\n      description: $description\n      expectedUpdatedAt: $expectedUpdatedAt\n    ) {\n      version {\n        version\n      }\n      dashboard {\n        updatedAt\n      }\n    }\n  }\n"): typeof import('./graphql').PublishDashboardDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ActivateDashboardVersion($token: String!, $version: Int!) {\n    activateDashboardVersion(token: $token, version: $version) {\n      publishedVersion\n    }\n  }\n"): typeof import('./graphql').ActivateDashboardVersionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RollbackDashboard($token: String!, $version: Int!, $expectedUpdatedAt: String) {\n    rollbackDashboard(token: $token, version: $version, expectedUpdatedAt: $expectedUpdatedAt) {\n      definition\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').RollbackDashboardDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteDashboard($token: String!) {\n    deleteDashboard(token: $token)\n  }\n"): typeof import('./graphql').DeleteDashboardDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DashboardSharing($token: String!) {\n    dashboard(token: $token) {\n      publishedVersion\n      token\n      sharedWith {\n        kind\n        token\n      }\n    }\n  }\n"): typeof import('./graphql').DashboardSharingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ShareDashboard($token: String!, $anchors: [ScopeAnchorInput!]!) {\n    shareDashboard(token: $token, anchors: $anchors) {\n      token\n      sharedWith {\n        kind\n        token\n      }\n    }\n  }\n"): typeof import('./graphql').ShareDashboardDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
