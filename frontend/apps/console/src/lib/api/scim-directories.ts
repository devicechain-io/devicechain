// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The SCIM directory of a connection of either protocol: what a provider writes a tenant's people
// and groups into. Also the group mappings of that tenant, which decide what its groups grant.
import { graphql } from '@/gql/user-management-admin';
import type { IdpRoleMappingInput, ScimDirectoryQuery } from '@/gql/user-management-admin/graphql';
import { ssoRequest } from './sso-request';

export type ScimDirectory = NonNullable<ScimDirectoryQuery['scimDirectory']>;
export type ScimToken = ScimDirectory['tokens'][number];
export type RoleMapping = IdpRoleMappingInput & { fullAuthority: boolean };
export type ConnectionProtocol = 'oidc' | 'saml';

const SCIM_DIRECTORY = graphql(`
  query ScimDirectory($token: String!) {
    scimDirectory(token: $token) {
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
`);

export async function getScimDirectory(token: string): Promise<ScimDirectory | null> {
  return (await ssoRequest(SCIM_DIRECTORY, { token })).scimDirectory ?? null;
}

const CREATE_SCIM_DIRECTORY = graphql(`
  mutation CreateScimDirectory($token: String!) {
    createScimDirectory(token: $token) {
      tenant
    }
  }
`);

export async function createScimDirectory(token: string): Promise<void> {
  await ssoRequest(CREATE_SCIM_DIRECTORY, { token });
}

const ISSUE_SCIM_TOKEN = graphql(`
  mutation IssueScimToken($token: String!, $expiresInDays: Int!) {
    issueScimToken(token: $token, expiresInDays: $expiresInDays) {
      value
    }
  }
`);

/** The value, which nothing can read again. */
export async function issueScimToken(token: string, expiresInDays: number): Promise<string> {
  return (await ssoRequest(ISSUE_SCIM_TOKEN, { token, expiresInDays })).issueScimToken.value;
}

const REVOKE_SCIM_TOKEN = graphql(`
  mutation RevokeScimToken($token: String!, $tokenId: ID!) {
    revokeScimToken(token: $token, tokenId: $tokenId)
  }
`);

export async function revokeScimToken(token: string, tokenId: string): Promise<void> {
  await ssoRequest(REVOKE_SCIM_TOKEN, { token, tokenId });
}

const SET_SCIM_GRANTS = graphql(`
  mutation SetScimGrants($token: String!, $enabled: Boolean!) {
    setScimGrants(token: $token, enabled: $enabled) {
      tenant
    }
  }
`);

export async function setScimGrants(token: string, enabled: boolean): Promise<void> {
  await ssoRequest(SET_SCIM_GRANTS, { token, enabled });
}

const DELETE_SCIM_DIRECTORY = graphql(`
  mutation DeleteScimDirectory($token: String!, $confirm: String!) {
    deleteScimDirectory(token: $token, confirm: $confirm)
  }
`);

/** `confirm` is what the person entered: the server compares it with the ID and the name, too. */
export async function deleteScimDirectory(token: string, confirm: string): Promise<void> {
  await ssoRequest(DELETE_SCIM_DIRECTORY, { token, confirm });
}

const OIDC_ROLE_MAPPINGS = graphql(`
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
`);

const SAML_ROLE_MAPPINGS = graphql(`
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
`);

/** The mappings of one tenant the connection serves. */
export async function getRoleMappings(protocol: ConnectionProtocol, token: string, tenant: string): Promise<RoleMapping[]> {
  const connection =
    protocol === 'saml'
      ? (await ssoRequest(SAML_ROLE_MAPPINGS, { token })).samlConnection
      : (await ssoRequest(OIDC_ROLE_MAPPINGS, { token })).idpConnection;
  return (connection?.roleMappings ?? []).filter((m) => m.tenant === tenant).map(({ group, role, fullAuthority }) => ({ group, role, fullAuthority }));
}

const SET_OIDC_ROLE_MAPPINGS = graphql(`
  mutation SetOidcRoleMappings($token: String!, $tenant: String!, $mappings: [IdpRoleMappingInput!]!, $acknowledgeFullAuthority: Boolean) {
    setIdpRoleMappings(connection: $token, tenant: $tenant, mappings: $mappings, acknowledgeFullAuthority: $acknowledgeFullAuthority) {
      token
    }
  }
`);

const SET_SAML_ROLE_MAPPINGS = graphql(`
  mutation SetSamlRoleMappings($token: String!, $mappings: [IdpRoleMappingInput!]!, $acknowledgeFullAuthority: Boolean) {
    setSamlRoleMappings(token: $token, mappings: $mappings, acknowledgeFullAuthority: $acknowledgeFullAuthority) {
      token
    }
  }
`);

/** Replaces the whole list. */
export async function setRoleMappings(
  protocol: ConnectionProtocol,
  token: string,
  tenant: string,
  mappings: IdpRoleMappingInput[],
  acknowledgeFullAuthority: boolean,
): Promise<void> {
  if (protocol === 'saml') await ssoRequest(SET_SAML_ROLE_MAPPINGS, { token, mappings, acknowledgeFullAuthority });
  else await ssoRequest(SET_OIDC_ROLE_MAPPINGS, { token, tenant, mappings, acknowledgeFullAuthority });
}
