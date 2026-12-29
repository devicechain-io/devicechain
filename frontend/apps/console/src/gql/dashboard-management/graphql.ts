/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** Fields for a new dashboard. */
export type DashboardCreateRequest = {
  /** The initial draft definition, as a JSON document of at most 1 MiB. */
  definition: string;
  /** Free-text description of what the dashboard is for. */
  description?: string | null | undefined;
  /** Human-readable name shown in dashboard lists. */
  name?: string | null | undefined;
  /** Unique identifier for the new dashboard within the tenant. */
  token: string;
};

/** Criteria for searching dashboards. */
export type DashboardSearchCriteria = {
  /**
   * (Preview: may change in a minor release.) Restrict matches to these dashboard record IDs before paging. Accepts up to 100
   * decimal IDs, including duplicates. An empty list matches nothing. Omit this field
   * to search without an ID filter. Only editors can look up unpublished dashboards by ID.
   */
  ids?: Array<string | number> | null | undefined;
  /**
   * Return only dashboards whose name contains this text. The match is a case-sensitive
   * literal substring match: % and _ in the text are ordinary characters, not wildcards.
   * At most 256 UTF-8 bytes, measured before any trimming; longer input is refused
   * with LIMIT_EXCEEDED.
   */
  name?: string | null | undefined;
  /** Page to return, starting at 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/** A setting that updateDashboard can explicitly remove from a draft definition. */
export type DashboardSetting =
  /** The top-level broadcast setting. */
  | 'BROADCAST'
  /** The canvas.depth setting. */
  | 'CANVAS_DEPTH';

/** What a public share link shows, and for how long. */
export type DashboardShareLinkInput = {
  /**
   * Token of a customer the dashboard is already
   * shared with. The link shows only that customer's devices.
   */
  customerToken: string;
  /** Token of the dashboard. */
  dashboardToken: string;
  /**
   * Seconds until the link stops working: at least
   * 300 and at most 604800 (seven days). Omitted means 86400 (one day).
   */
  expiresInSeconds?: number | null | undefined;
  /**
   * The version the link shows. It must be the
   * version viewers are served now; publishing later does not move the link.
   */
  version: number;
};

/**
 * A partial update to a dashboard's draft. Omit a field to leave the stored value alone,
 * send a value to set it, or send an explicit null to clear it. The dashboard is named by
 * the mutation's token argument, so there is no token here.
 */
export type DashboardUpdateRequest = {
  /**
   * New draft definition (JSON, at most 1 MiB). Omit it to keep the stored definition;
   * an explicit null is refused, because a dashboard must have a definition.
   */
  definition?: string | null | undefined;
  /** New description, or null to clear it. */
  description?: string | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
};

/** A customer or group to share with. */
export type ScopeAnchorInput = {
  /** What the anchor names. */
  kind: ScopeAnchorKind;
  /** Token of the customer or group. */
  token: string;
};

/** What a scope anchor names. */
export type ScopeAnchorKind =
  /** A customer, named by its token. */
  | 'CUSTOMER'
  /** An entity group, named by its token. */
  | 'GROUP';

export type DashboardsQueryVariables = Exact<{
  criteria: DashboardSearchCriteria;
}>;


export type DashboardsQuery = { dashboards: { results: Array<{ id: string, token: string, name: string | null, description: string | null, createdAt: string | null, updatedAt: string | null, publishedVersion: number | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type DashboardShareLinkMetadataFragment = { id: string, customerToken: string, version: number, createdAt: string, expiresAt: string, revokedAt: string | null };

export type ListDashboardShareLinksQueryVariables = Exact<{
  token: string;
  offset: number;
}>;


export type ListDashboardShareLinksQuery = { dashboardShareLinks: Array<{ id: string, customerToken: string, version: number, createdAt: string, expiresAt: string, revokedAt: string | null }> };

export type IssueDashboardShareLinkMutationVariables = Exact<{
  input: DashboardShareLinkInput;
}>;


export type IssueDashboardShareLinkMutation = { createDashboardShareLink: { credential: string, link: { id: string, customerToken: string, version: number, createdAt: string, expiresAt: string, revokedAt: string | null } } };

export type RevokeDashboardShareLinkMutationVariables = Exact<{
  id: string | number;
}>;


export type RevokeDashboardShareLinkMutation = { revokeDashboardShareLink: { id: string, customerToken: string, version: number, createdAt: string, expiresAt: string, revokedAt: string | null } };

export type DashboardQueryVariables = Exact<{
  token: string;
}>;


export type DashboardQuery = { dashboard: { id: string, token: string, name: string | null, description: string | null, definition: string, updatedAt: string | null, publishedVersion: number | null } | null };

export type DashboardPublishedVersionQueryVariables = Exact<{
  token: string;
}>;


export type DashboardPublishedVersionQuery = { dashboard: { publishedVersion: number | null } | null };

export type PublishedDashboardQueryVariables = Exact<{
  token: string;
}>;


export type PublishedDashboardQuery = { publishedDashboard: { id: string, token: string, name: string | null, description: string | null, version: number, publishedAt: string, definition: string } | null };

export type PublishedDashboardWithoutIdQueryVariables = Exact<{
  token: string;
}>;


export type PublishedDashboardWithoutIdQuery = { publishedDashboard: { token: string, name: string | null, description: string | null, version: number, publishedAt: string, definition: string } | null };

export type CreateDashboardMutationVariables = Exact<{
  request: DashboardCreateRequest;
}>;


export type CreateDashboardMutation = { createDashboard: { token: string } };

export type UpdateDashboardMutationVariables = Exact<{
  token: string;
  request: DashboardUpdateRequest;
  expectedUpdatedAt?: string | null | undefined;
}>;


export type UpdateDashboardMutation = { updateDashboard: { token: string, name: string | null, updatedAt: string | null, definition: string } };

export type UpdateDashboardWithClearSettingsMutationVariables = Exact<{
  token: string;
  request: DashboardUpdateRequest;
  expectedUpdatedAt?: string | null | undefined;
  clearSettings?: Array<DashboardSetting> | DashboardSetting | null | undefined;
}>;


export type UpdateDashboardWithClearSettingsMutation = { updateDashboard: { token: string, name: string | null, updatedAt: string | null, definition: string } };

export type DashboardVersionsQueryVariables = Exact<{
  token: string;
  limit?: number | null | undefined;
}>;


export type DashboardVersionsQuery = { dashboardVersions: Array<{ version: number, label: string | null, description: string | null, publishedAt: string, publishedBy: string | null }> };

export type DashboardVersionDefinitionQueryVariables = Exact<{
  token: string;
  version: number;
}>;


export type DashboardVersionDefinitionQuery = { dashboardVersion: { definition: string } | null };

export type PublishDashboardMutationVariables = Exact<{
  token: string;
  label?: string | null | undefined;
  description?: string | null | undefined;
  expectedUpdatedAt?: string | null | undefined;
}>;


export type PublishDashboardMutation = { publishDashboard: { version: { version: number }, dashboard: { updatedAt: string | null } } };

export type ActivateDashboardVersionMutationVariables = Exact<{
  token: string;
  version: number;
}>;


export type ActivateDashboardVersionMutation = { activateDashboardVersion: { publishedVersion: number | null } };

export type RollbackDashboardMutationVariables = Exact<{
  token: string;
  version: number;
  expectedUpdatedAt?: string | null | undefined;
}>;


export type RollbackDashboardMutation = { rollbackDashboard: { definition: string, updatedAt: string | null } };

export type DeleteDashboardMutationVariables = Exact<{
  token: string;
}>;


export type DeleteDashboardMutation = { deleteDashboard: boolean };

export type DashboardSharingQueryVariables = Exact<{
  token: string;
}>;


export type DashboardSharingQuery = { dashboard: { publishedVersion: number | null, token: string, sharedWith: Array<{ kind: ScopeAnchorKind, token: string }> } | null };

export type ShareDashboardMutationVariables = Exact<{
  token: string;
  anchors: Array<ScopeAnchorInput> | ScopeAnchorInput;
}>;


export type ShareDashboardMutation = { shareDashboard: { token: string, sharedWith: Array<{ kind: ScopeAnchorKind, token: string }> } };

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
export const DashboardShareLinkMetadataFragmentDoc = new TypedDocumentString(`
    fragment DashboardShareLinkMetadata on DashboardShareLink {
  id
  customerToken
  version
  createdAt
  expiresAt
  revokedAt
}
    `, {"fragmentName":"DashboardShareLinkMetadata"}) as unknown as TypedDocumentString<DashboardShareLinkMetadataFragment, unknown>;
export const DashboardsDocument = new TypedDocumentString(`
    query Dashboards($criteria: DashboardSearchCriteria!) {
  dashboards(criteria: $criteria) {
    results {
      id
      token
      name
      description
      createdAt
      updatedAt
      publishedVersion
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DashboardsQuery, DashboardsQueryVariables>;
export const ListDashboardShareLinksDocument = new TypedDocumentString(`
    query ListDashboardShareLinks($token: String!, $offset: Int!) {
  dashboardShareLinks(token: $token, offset: $offset) {
    ...DashboardShareLinkMetadata
  }
}
    fragment DashboardShareLinkMetadata on DashboardShareLink {
  id
  customerToken
  version
  createdAt
  expiresAt
  revokedAt
}`) as unknown as TypedDocumentString<ListDashboardShareLinksQuery, ListDashboardShareLinksQueryVariables>;
export const IssueDashboardShareLinkDocument = new TypedDocumentString(`
    mutation IssueDashboardShareLink($input: DashboardShareLinkInput!) {
  createDashboardShareLink(input: $input) {
    link {
      ...DashboardShareLinkMetadata
    }
    credential
  }
}
    fragment DashboardShareLinkMetadata on DashboardShareLink {
  id
  customerToken
  version
  createdAt
  expiresAt
  revokedAt
}`) as unknown as TypedDocumentString<IssueDashboardShareLinkMutation, IssueDashboardShareLinkMutationVariables>;
export const RevokeDashboardShareLinkDocument = new TypedDocumentString(`
    mutation RevokeDashboardShareLink($id: ID!) {
  revokeDashboardShareLink(id: $id) {
    ...DashboardShareLinkMetadata
  }
}
    fragment DashboardShareLinkMetadata on DashboardShareLink {
  id
  customerToken
  version
  createdAt
  expiresAt
  revokedAt
}`) as unknown as TypedDocumentString<RevokeDashboardShareLinkMutation, RevokeDashboardShareLinkMutationVariables>;
export const DashboardDocument = new TypedDocumentString(`
    query Dashboard($token: String!) {
  dashboard(token: $token) {
    id
    token
    name
    description
    definition
    updatedAt
    publishedVersion
  }
}
    `) as unknown as TypedDocumentString<DashboardQuery, DashboardQueryVariables>;
export const DashboardPublishedVersionDocument = new TypedDocumentString(`
    query DashboardPublishedVersion($token: String!) {
  dashboard(token: $token) {
    publishedVersion
  }
}
    `) as unknown as TypedDocumentString<DashboardPublishedVersionQuery, DashboardPublishedVersionQueryVariables>;
export const PublishedDashboardDocument = new TypedDocumentString(`
    query PublishedDashboard($token: String!) {
  publishedDashboard(token: $token) {
    id
    token
    name
    description
    version
    publishedAt
    definition
  }
}
    `) as unknown as TypedDocumentString<PublishedDashboardQuery, PublishedDashboardQueryVariables>;
export const PublishedDashboardWithoutIdDocument = new TypedDocumentString(`
    query PublishedDashboardWithoutId($token: String!) {
  publishedDashboard(token: $token) {
    token
    name
    description
    version
    publishedAt
    definition
  }
}
    `) as unknown as TypedDocumentString<PublishedDashboardWithoutIdQuery, PublishedDashboardWithoutIdQueryVariables>;
export const CreateDashboardDocument = new TypedDocumentString(`
    mutation CreateDashboard($request: DashboardCreateRequest!) {
  createDashboard(request: $request) {
    token
  }
}
    `) as unknown as TypedDocumentString<CreateDashboardMutation, CreateDashboardMutationVariables>;
export const UpdateDashboardDocument = new TypedDocumentString(`
    mutation UpdateDashboard($token: String!, $request: DashboardUpdateRequest!, $expectedUpdatedAt: String) {
  updateDashboard(
    token: $token
    request: $request
    expectedUpdatedAt: $expectedUpdatedAt
  ) {
    token
    name
    updatedAt
    definition
  }
}
    `) as unknown as TypedDocumentString<UpdateDashboardMutation, UpdateDashboardMutationVariables>;
export const UpdateDashboardWithClearSettingsDocument = new TypedDocumentString(`
    mutation UpdateDashboardWithClearSettings($token: String!, $request: DashboardUpdateRequest!, $expectedUpdatedAt: String, $clearSettings: [DashboardSetting!]) {
  updateDashboard(
    token: $token
    request: $request
    expectedUpdatedAt: $expectedUpdatedAt
    clearSettings: $clearSettings
  ) {
    token
    name
    updatedAt
    definition
  }
}
    `) as unknown as TypedDocumentString<UpdateDashboardWithClearSettingsMutation, UpdateDashboardWithClearSettingsMutationVariables>;
export const DashboardVersionsDocument = new TypedDocumentString(`
    query DashboardVersions($token: String!, $limit: Int) {
  dashboardVersions(token: $token, limit: $limit) {
    version
    label
    description
    publishedAt
    publishedBy
  }
}
    `) as unknown as TypedDocumentString<DashboardVersionsQuery, DashboardVersionsQueryVariables>;
export const DashboardVersionDefinitionDocument = new TypedDocumentString(`
    query DashboardVersionDefinition($token: String!, $version: Int!) {
  dashboardVersion(token: $token, version: $version) {
    definition
  }
}
    `) as unknown as TypedDocumentString<DashboardVersionDefinitionQuery, DashboardVersionDefinitionQueryVariables>;
export const PublishDashboardDocument = new TypedDocumentString(`
    mutation PublishDashboard($token: String!, $label: String, $description: String, $expectedUpdatedAt: String) {
  publishDashboard(
    token: $token
    label: $label
    description: $description
    expectedUpdatedAt: $expectedUpdatedAt
  ) {
    version {
      version
    }
    dashboard {
      updatedAt
    }
  }
}
    `) as unknown as TypedDocumentString<PublishDashboardMutation, PublishDashboardMutationVariables>;
export const ActivateDashboardVersionDocument = new TypedDocumentString(`
    mutation ActivateDashboardVersion($token: String!, $version: Int!) {
  activateDashboardVersion(token: $token, version: $version) {
    publishedVersion
  }
}
    `) as unknown as TypedDocumentString<ActivateDashboardVersionMutation, ActivateDashboardVersionMutationVariables>;
export const RollbackDashboardDocument = new TypedDocumentString(`
    mutation RollbackDashboard($token: String!, $version: Int!, $expectedUpdatedAt: String) {
  rollbackDashboard(
    token: $token
    version: $version
    expectedUpdatedAt: $expectedUpdatedAt
  ) {
    definition
    updatedAt
  }
}
    `) as unknown as TypedDocumentString<RollbackDashboardMutation, RollbackDashboardMutationVariables>;
export const DeleteDashboardDocument = new TypedDocumentString(`
    mutation DeleteDashboard($token: String!) {
  deleteDashboard(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteDashboardMutation, DeleteDashboardMutationVariables>;
export const DashboardSharingDocument = new TypedDocumentString(`
    query DashboardSharing($token: String!) {
  dashboard(token: $token) {
    publishedVersion
    token
    sharedWith {
      kind
      token
    }
  }
}
    `) as unknown as TypedDocumentString<DashboardSharingQuery, DashboardSharingQueryVariables>;
export const ShareDashboardDocument = new TypedDocumentString(`
    mutation ShareDashboard($token: String!, $anchors: [ScopeAnchorInput!]!) {
  shareDashboard(token: $token, anchors: $anchors) {
    token
    sharedWith {
      kind
      token
    }
  }
}
    `) as unknown as TypedDocumentString<ShareDashboardMutation, ShareDashboardMutationVariables>;