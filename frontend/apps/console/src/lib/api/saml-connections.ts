// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The SAML connections an operator sets up for one tenant each, beside the OpenID Connect ones in
// identity-providers.ts. Mutations select only `token`: the page re-reads after every write.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/user-management-admin';
import type {
  SamlConnectionCreateRequest,
  SamlConnectionQuery,
  SamlConnectionsQuery,
  SamlServiceProviderQuery,
  SsoPreviewsQuery,
} from '@/gql/user-management-admin/graphql';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';
import { ssoRequest } from './sso-request';

export type SamlConnectionListItem = SamlConnectionsQuery['samlConnections'][number];
export type SamlConnection = NonNullable<SamlConnectionQuery['samlConnection']>;
export type SamlCertificate = SamlConnection['certificates'][number];
export type SamlServiceProvider = NonNullable<SamlServiceProviderQuery['samlServiceProvider']>;
export type SsoPreviews = Pick<SsoPreviewsQuery['ssoPreviews'], 'saml' | 'scim'>;
export type { SamlConnectionCreateRequest };

const opts = { identity: true } as const;

const SSO_PREVIEWS = graphql(`
  query SsoPreviews {
    ssoPreviews {
      saml
      scim
    }
  }
`);

/** What the operator switched on. A service of the release before has neither. */
export async function getSsoPreviews(): Promise<SsoPreviews> {
  try {
    return (await gql('user-management/admin', SSO_PREVIEWS, undefined, opts)).ssoPreviews;
  } catch (err) {
    if (refusedAsUnserved(err, [unservedField('Query', 'ssoPreviews')])) return { saml: false, scim: false };
    throw err;
  }
}

const SAML_CONNECTIONS = graphql(`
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
`);

export async function listSamlConnections(): Promise<SamlConnectionListItem[]> {
  try {
    return (await gql('user-management/admin', SAML_CONNECTIONS, undefined, opts)).samlConnections;
  } catch (err) {
    if (refusedAsUnserved(err, [unservedField('Query', 'samlConnections')])) return [];
    throw err;
  }
}

const SAML_CONNECTION = graphql(`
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
`);

export async function getSamlConnection(token: string): Promise<SamlConnection | null> {
  const data = await ssoRequest(SAML_CONNECTION, { token });
  return data.samlConnection ?? null;
}

const SAML_SERVICE_PROVIDER = graphql(`
  query SamlServiceProvider($token: String!) {
    samlServiceProvider(token: $token) {
      entityId
      acsUrl
      metadata
    }
  }
`);

export async function getSamlServiceProvider(token: string): Promise<SamlServiceProvider | null> {
  const data = await ssoRequest(SAML_SERVICE_PROVIDER, { token });
  return data.samlServiceProvider ?? null;
}

const CREATE_SAML_CONNECTION = graphql(`
  mutation CreateSamlConnection($request: SamlConnectionCreateRequest!) {
    createSamlConnection(request: $request) {
      token
    }
  }
`);

export async function createSamlConnection(request: SamlConnectionCreateRequest): Promise<{ token: string }> {
  const data = await ssoRequest(CREATE_SAML_CONNECTION, { request });
  return data.createSamlConnection;
}

const IMPORT_SAML_METADATA = graphql(`
  mutation ImportSamlMetadata($token: String!, $metadata: String!) {
    importSamlMetadata(token: $token, metadata: $metadata) {
      token
    }
  }
`);

export async function importSamlMetadata(token: string, metadata: string): Promise<void> {
  await ssoRequest(IMPORT_SAML_METADATA, { token, metadata });
}

// Everything that gives trust carries the revision that is ON SCREEN. The server refuses with
// STALE_WRITE when anything changed since, so nobody approves what they have not seen.
const APPROVE_SAML_ENDPOINT = graphql(`
  mutation ApproveSamlEndpoint($token: String!, $ssoUrl: String!, $trustRevision: Int!) {
    approveSamlEndpoint(token: $token, ssoUrl: $ssoUrl, trustRevision: $trustRevision) {
      token
    }
  }
`);

export async function approveSamlEndpoint(token: string, ssoUrl: string, trustRevision: number): Promise<void> {
  await ssoRequest(APPROVE_SAML_ENDPOINT, { token, ssoUrl, trustRevision });
}

const CONFIRM_SAML_CERTIFICATE = graphql(`
  mutation ConfirmSamlCertificate($token: String!, $fingerprintSha256: String!, $trustRevision: Int!) {
    confirmSamlCertificate(token: $token, fingerprintSha256: $fingerprintSha256, trustRevision: $trustRevision) {
      token
    }
  }
`);

export async function confirmSamlCertificate(token: string, fingerprintSha256: string, trustRevision: number): Promise<void> {
  await ssoRequest(CONFIRM_SAML_CERTIFICATE, { token, fingerprintSha256, trustRevision });
}

const SET_SAML_AUTHN_CONTEXTS = graphql(`
  mutation SetSamlAuthnContexts($token: String!, $authnContexts: [String!]!, $trustRevision: Int!) {
    setSamlAuthnContexts(token: $token, authnContexts: $authnContexts, trustRevision: $trustRevision) {
      token
    }
  }
`);

export async function setSamlAuthnContexts(token: string, authnContexts: string[], trustRevision: number): Promise<void> {
  await ssoRequest(SET_SAML_AUTHN_CONTEXTS, { token, authnContexts, trustRevision });
}

const ENABLE_SAML_CONNECTION = graphql(`
  mutation EnableSamlConnection($token: String!, $trustRevision: Int!) {
    enableSamlConnection(token: $token, trustRevision: $trustRevision) {
      token
    }
  }
`);

export async function enableSamlConnection(token: string, trustRevision: number): Promise<void> {
  await ssoRequest(ENABLE_SAML_CONNECTION, { token, trustRevision });
}

const RETIRE_SAML_CERTIFICATE = graphql(`
  mutation RetireSamlCertificate($token: String!, $fingerprintSha256: String!) {
    retireSamlCertificate(token: $token, fingerprintSha256: $fingerprintSha256) {
      token
    }
  }
`);

export async function retireSamlCertificate(token: string, fingerprintSha256: string): Promise<void> {
  await ssoRequest(RETIRE_SAML_CERTIFICATE, { token, fingerprintSha256 });
}

const DISABLE_SAML_CONNECTION = graphql(`
  mutation DisableSamlConnection($token: String!) {
    disableSamlConnection(token: $token) {
      token
    }
  }
`);

export async function disableSamlConnection(token: string): Promise<void> {
  await ssoRequest(DISABLE_SAML_CONNECTION, { token });
}

const ADD_SAML_DOMAIN = graphql(`
  mutation AddSamlDomain($token: String!, $domain: String!) {
    addSamlDomain(token: $token, domain: $domain) {
      token
    }
  }
`);

export async function addSamlDomain(token: string, domain: string): Promise<void> {
  await ssoRequest(ADD_SAML_DOMAIN, { token, domain });
}

const REMOVE_SAML_DOMAIN = graphql(`
  mutation RemoveSamlDomain($token: String!, $domain: String!) {
    removeSamlDomain(token: $token, domain: $domain) {
      token
    }
  }
`);

export async function removeSamlDomain(token: string, domain: string): Promise<void> {
  await ssoRequest(REMOVE_SAML_DOMAIN, { token, domain });
}

const DELETE_SAML_CONNECTION = graphql(`
  mutation DeleteSamlConnection($token: String!) {
    deleteSamlConnection(token: $token)
  }
`);

export async function deleteSamlConnection(token: string): Promise<void> {
  await ssoRequest(DELETE_SAML_CONNECTION, { token });
}

const LINK_IDENTITY = graphql(`
  mutation LinkIdentity($email: String!, $connection: String!, $subject: String!) {
    linkIdentity(email: $email, connection: $connection, subject: $subject)
  }
`);

export async function linkIdentity(email: string, connection: string, subject: string): Promise<void> {
  await gql('user-management/admin', LINK_IDENTITY, { email, connection, subject }, opts);
}

const UNLINK_IDENTITY = graphql(`
  mutation UnlinkIdentity($email: String!, $connection: String!) {
    unlinkIdentity(email: $email, connection: $connection)
  }
`);

/** False when that account has no link on the connection. */
export async function unlinkIdentity(email: string, connection: string): Promise<boolean> {
  return (await gql('user-management/admin', UNLINK_IDENTITY, { email, connection }, opts)).unlinkIdentity;
}
