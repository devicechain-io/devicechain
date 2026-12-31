// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The SCIM directory of a connection of either protocol: what a provider writes a tenant's people
// and groups into. Also the group mappings of that tenant, which decide what its groups grant.
//
// 🔴 A WRITE SAYS WHAT THE PERSON SAW: the directory's ID, or the list of mappings it replaces. The
// connection can have another directory by now, for another tenant; the server then refuses.
import { graphql } from '@/gql/user-management-admin';
import type { IdpRoleMappingInput, IssueScimTokenMutation, ScimDirectoryQuery } from '@/gql/user-management-admin/graphql';
import { ssoRequest } from './sso-request';

export type ScimDirectory = NonNullable<ScimDirectoryQuery['scimDirectory']>;
export type ScimToken = ScimDirectory['tokens'][number];
export type RoleMapping = IdpRoleMappingInput & { fullAuthority: boolean };
export type ConnectionProtocol = 'oidc' | 'saml';

const SCIM_DIRECTORY = graphql(`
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
  mutation IssueScimToken($token: String!, $directory: ID!, $expiresInDays: Int!) {
    issueScimToken(token: $token, directory: $directory, expiresInDays: $expiresInDays) {
      id
      value
    }
  }
`);

export type IssuedScimToken = IssueScimTokenMutation['issueScimToken'];

/** The ID, as the directory lists it, and the value, which nothing can read again. */
export async function issueScimToken(token: string, directory: string, expiresInDays: number): Promise<IssuedScimToken> {
  return (await ssoRequest(ISSUE_SCIM_TOKEN, { token, directory, expiresInDays })).issueScimToken;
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
  mutation SetScimGrants($token: String!, $directory: ID!, $enabled: Boolean!) {
    setScimGrants(token: $token, directory: $directory, enabled: $enabled) {
      tenant
    }
  }
`);

export async function setScimGrants(token: string, directory: string, enabled: boolean): Promise<void> {
  await ssoRequest(SET_SCIM_GRANTS, { token, directory, enabled });
}

const DELETE_SCIM_DIRECTORY = graphql(`
  mutation DeleteScimDirectory($token: String!, $directory: ID!, $confirm: String!) {
    deleteScimDirectory(token: $token, directory: $directory, confirm: $confirm)
  }
`);

/** `confirm` is what the person entered: the server compares it with the ID and the name, too. */
export async function deleteScimDirectory(token: string, directory: string, confirm: string): Promise<void> {
  await ssoRequest(DELETE_SCIM_DIRECTORY, { token, directory, confirm });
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
  mutation SetOidcRoleMappings(
    $token: String!
    $tenant: String!
    $mappings: [IdpRoleMappingInput!]!
    $expectedMappings: [IdpRoleMappingInput!]!
    $acknowledgeFullAuthority: Boolean
  ) {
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
`);

const SET_SAML_ROLE_MAPPINGS = graphql(`
  mutation SetSamlRoleMappings(
    $token: String!
    $mappings: [IdpRoleMappingInput!]!
    $expectedMappings: [IdpRoleMappingInput!]!
    $acknowledgeFullAuthority: Boolean
  ) {
    setSamlRoleMappings(
      token: $token
      mappings: $mappings
      expectedMappings: $expectedMappings
      acknowledgeFullAuthority: $acknowledgeFullAuthority
    ) {
      token
    }
  }
`);

/** Replaces the whole list, if it still is `expectedMappings`. */
export async function setRoleMappings(
  protocol: ConnectionProtocol,
  token: string,
  tenant: string,
  mappings: IdpRoleMappingInput[],
  expectedMappings: IdpRoleMappingInput[],
  acknowledgeFullAuthority: boolean,
): Promise<void> {
  if (protocol === 'saml') await ssoRequest(SET_SAML_ROLE_MAPPINGS, { token, mappings, expectedMappings, acknowledgeFullAuthority });
  else await ssoRequest(SET_OIDC_ROLE_MAPPINGS, { token, tenant, mappings, expectedMappings, acknowledgeFullAuthority });
}
