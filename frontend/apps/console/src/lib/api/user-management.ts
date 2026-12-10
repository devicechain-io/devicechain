// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations against the user-management service (ADR-008 RBAC).
import { gql, resolveAuthToken } from '@devicechain/client';
import { graphql } from '@/gql/user-management';
import { refusedAsUnserved, unservedArgument } from './rolling-upgrade';
import type {
  LoginMutation,
  SelectTenantMutation,
  CurrentTenantQuery,
  MeQuery,
} from '@/gql/user-management/graphql';

// Public types are derived from the generated operation results so they always
// reflect the actual selection sets and can never drift from the schema.
export type IdentityAuth = LoginMutation['login'];
export type Membership = IdentityAuth['memberships'][number];
export type AuthToken = SelectTenantMutation['selectTenant'];
export type CurrentTenant = CurrentTenantQuery['tenant'];
export type CurrentUser = MeQuery['me'];

// ── Auth (unauthenticated) ──────────────────────────────────────────────
//
// Login is two-step (ADR-033): email/password authenticates the global identity
// and returns an instance-scoped identity token + the tenants it may act in; the
// caller picks one via selectTenant to get the tenant-scoped session pair.

const LOGIN = graphql(`
  mutation Login($email: String!, $password: String!) {
    login(email: $email, password: $password) {
      identityToken
      expiresAt
      superuser
      memberships {
        tenant
        roles
        ssoRequired
      }
    }
  }
`);

export async function login(email: string, password: string): Promise<IdentityAuth> {
  const data = await gql('user-management', LOGIN, { email, password }, { anonymous: true });
  return data.login;
}

// An account with two-factor authentication on does not get its token from login: login fails
// with the error code MFA_CHALLENGE (see lib/api/mfa.ts, mfaChallengeOf) and verifyMfa finishes
// the sign-in with a code. It answers exactly what login answers, so everything after is shared.
const VERIFY_MFA = graphql(`
  mutation VerifyMfa($challenge: String!, $code: String!) {
    verifyMfa(challenge: $challenge, code: $code) {
      identityToken
      expiresAt
      superuser
      memberships {
        tenant
        roles
        ssoRequired
      }
    }
  }
`);

export async function verifyMfa(challenge: string, code: string): Promise<IdentityAuth> {
  const data = await gql('user-management', VERIFY_MFA, { challenge, code }, { anonymous: true });
  return data.verifyMfa;
}

// ── Single sign-on (unauthenticated) ────────────────────────────────────
//
// beginSso answers with where to send the browser (the identity provider's own sign-in
// page), or null when the email's domain has no connection. The address is navigated to
// exactly as given. completeSso redeems the one-time `code` the provider's callback put on
// the return address, with the secret whose hash beginSso was given, and returns what
// login returns, so the two paths share everything after this point.

const BEGIN_SSO = graphql(`
  mutation BeginSso($email: String, $connection: String, $returnTo: String!, $codeChallenge: String!) {
    beginSso(
      email: $email
      connection: $connection
      returnTo: $returnTo
      codeChallenge: $codeChallenge
    ) {
      authorizationUrl
    }
  }
`);

export interface BeginSsoRequest {
  email?: string;
  connection?: string;
  returnTo: string;
  codeChallenge: string;
}

/** The provider's authorization address, or null when no connection speaks for the email. */
export async function beginSso(req: BeginSsoRequest): Promise<string | null> {
  const data = await gql('user-management', BEGIN_SSO, { ...req }, { anonymous: true });
  return data.beginSso?.authorizationUrl ?? null;
}

const COMPLETE_SSO = graphql(`
  mutation CompleteSso($code: String!, $codeVerifier: String!) {
    completeSso(code: $code, codeVerifier: $codeVerifier) {
      identityToken
      expiresAt
      superuser
      memberships {
        tenant
        roles
        ssoRequired
      }
    }
  }
`);

export async function completeSso(code: string, codeVerifier: string): Promise<IdentityAuth> {
  const data = await gql('user-management', COMPLETE_SSO, { code, codeVerifier }, { anonymous: true });
  return data.completeSso;
}

// beginSsoLink starts linking the signed-in person's own account to their identity. The
// server picks the connection from the identity's own email domain; the caller names none. It
// takes the identity token of a PASSWORD sign-in and answers with where to send the browser,
// as beginSso does; the provider then returns to the completion page with `linked=1` or
// `error=`. A refusal carries extensions.code (SSO_LINK_*).
const BEGIN_SSO_LINK = graphql(`
  mutation BeginSsoLink($identityToken: String!, $returnTo: String!) {
    beginSsoLink(identityToken: $identityToken, returnTo: $returnTo) {
      authorizationUrl
    }
  }
`);

// The same begin with the fresh sign-in an account whose password came from an invitation must
// give (SSO_LINK_STEP_UP_REQUIRED / SSO_LINK_MFA_REQUIRED). A separate document, sent only with
// a password: a server of the previous release does not know these arguments, and the plain
// document above must keep working against it during an upgrade.
const BEGIN_SSO_LINK_STEP_UP = graphql(`
  mutation BeginSsoLinkStepUp(
    $identityToken: String!
    $returnTo: String!
    $password: String!
    $mfaCode: String
  ) {
    beginSsoLink(
      identityToken: $identityToken
      returnTo: $returnTo
      password: $password
      mfaCode: $mfaCode
    ) {
      authorizationUrl
    }
  }
`);

// An older server's refusal of the step-up arguments.
const STEP_UP_ARGUMENTS = [
  unservedArgument('Mutation', 'beginSsoLink', 'password'),
  unservedArgument('Mutation', 'beginSsoLink', 'mfaCode'),
];

/** A step-up that reached a service still on the previous release, during an upgrade. */
export class SsoLinkUpgradeInProgressError extends Error {
  constructor() {
    super('The service is being upgraded; try linking again in a moment.');
    this.name = 'SsoLinkUpgradeInProgressError';
  }
}

export interface BeginSsoLinkRequest {
  identityToken: string;
  returnTo: string;
  /** The password again, for the step-up; leave out otherwise. */
  password?: string;
  /** A code from the authenticator, with the password, when the account has a second factor. */
  mfaCode?: string;
}

/**
 * The provider's authorization address to navigate the browser to, exactly as given. The
 * response also sets the HttpOnly cookie that binds the link to this browser.
 */
export async function beginSsoLink(req: BeginSsoLinkRequest): Promise<string> {
  if (req.password) {
    try {
      const data = await gql(
        'user-management',
        BEGIN_SSO_LINK_STEP_UP,
        {
          identityToken: req.identityToken,
          returnTo: req.returnTo,
          password: req.password,
          mfaCode: req.mfaCode || null,
        },
        { anonymous: true },
      );
      return data.beginSsoLink.authorizationUrl;
    } catch (err) {
      // A pod of the previous release, during an upgrade, takes no step-up at all. Beginning
      // there without it would link an account the step-up exists for without one, so the
      // console does not: it asks the person to try again, which an upgraded pod will take.
      if (refusedAsUnserved(err, STEP_UP_ARGUMENTS)) throw new SsoLinkUpgradeInProgressError();
      throw err;
    }
  }
  const data = await gql(
    'user-management',
    BEGIN_SSO_LINK,
    { identityToken: req.identityToken, returnTo: req.returnTo },
    { anonymous: true },
  );
  return data.beginSsoLink.authorizationUrl;
}

const SELECT_TENANT = graphql(`
  mutation SelectTenant($identityToken: String!, $tenant: String!) {
    selectTenant(identityToken: $identityToken, tenant: $tenant) {
      accessToken
      refreshToken
      expiresAt
    }
  }
`);

export async function selectTenant(identityToken: string, tenant: string): Promise<AuthToken> {
  const data = await gql(
    'user-management',
    SELECT_TENANT,
    { identityToken, tenant },
    { anonymous: true },
  );
  return data.selectTenant;
}

const IDENTITY_MEMBERSHIPS = graphql(`
  query IdentityMemberships($identityToken: String!) {
    identityMemberships(identityToken: $identityToken) {
      tenant
      roles
      ssoRequired
    }
  }
`);

// getIdentityMemberships re-reads the caller's live memberships from a valid
// identity token so the tenant picker reflects a mid-session membership change
// without a re-login. Runs anonymously — the token is validated as an argument.
export async function getIdentityMemberships(identityToken: string): Promise<Membership[]> {
  const data = await gql(
    'user-management',
    IDENTITY_MEMBERSHIPS,
    { identityToken },
    { anonymous: true },
  );
  return data.identityMemberships;
}

const REFRESH = graphql(`
  mutation Refresh($refreshToken: String!) {
    refresh(refreshToken: $refreshToken) {
      accessToken
      refreshToken
      expiresAt
    }
  }
`);

export async function refresh(refreshToken: string): Promise<AuthToken> {
  const data = await gql(
    'user-management',
    REFRESH,
    { refreshToken },
    { anonymous: true },
  );
  return data.refresh;
}

// logout ends the sign-in a token belongs to on the SERVER: every refresh token and
// identity token minted from that sign-in stops working, rather than living out its
// lifetime in whatever copy of it survives the browser. Anonymous - the token is the
// argument - so it works for a session whose access token has already lapsed.
//
// It names the console as the app to come back to, so a sign-in through a connection set
// to sign people out at the identity provider too is answered with the provider's sign-out
// address (null otherwise). The server has ended the sign-in either way, and it builds the
// return address itself: the console never supplies one.
const LOGOUT = graphql(`
  mutation Logout($token: String!) {
    logout(token: $token, returnTo: CONSOLE) {
      providerSignOutUrl
    }
  }
`);

export async function logout(token: string): Promise<string | null> {
  const data = await gql('user-management', LOGOUT, { token }, { anonymous: true });
  if (!data.logout) throw new Error('The server did not confirm the sign-out');
  return providerSignOutTarget(data.logout.providerSignOutUrl ?? null);
}

/**
 * The provider sign-out address the server answered, if it is one a browser may be sent
 * to: an absolute http(s) URL. Anything else (a `javascript:` URL, a relative path) is
 * dropped rather than navigated to, so a malformed answer degrades to signing out here only.
 */
export function providerSignOutTarget(raw: string | null): string | null {
  if (!raw) return null;
  try {
    const u = new URL(raw);
    return u.protocol === 'https:' || u.protocol === 'http:' ? u.toString() : null;
  } catch {
    return null;
  }
}

// ── Current tenant (authenticated) ──────────────────────────────────────
//
// Describes the tenant the caller is acting within — resolved server-side from
// the access token, so it takes no arguments. Backs the console's tenant header
// (name + token); the shape will grow to carry branding.

// The query and every tenant mutation select the SAME Tenant shape through this one
// fragment, so a mutation result can be written straight into the tenant cache
// (ADR-038 §1.2) and no surface can drift from the others.
//
// 🔴 It is a FRAGMENT rather than four hand-copied selection sets, and that is a
// direct lesson from #704: the console was deleting fields on save precisely because
// the same selection existed in several places and a new field landed in some of
// them. A field added here reaches the query and all three mutations at once, or it
// reaches none of them.
// Declared as a bare call rather than bound to a name: codegen finds it by scanning
// for graphql() templates, and every document below refers to it by its GraphQL name,
// so a binding would only be an unused local.
graphql(`
  fragment TenantFields on Tenant {
    token
    name
    description
    branding {
      title
      logo
      logoMaxHeight
      primary
      background
      foreground
      accent
      updatedAt
    }
    brandingOverride {
      title
      logo
      logoMaxHeight
      primary
      background
      foreground
      accent
      updatedAt
    }
    basemap {
      tileUrl
      attribution
      centerLat
      centerLon
      zoom
    }
    basemapOverride {
      tileUrl
      attribution
      centerLat
      centerLon
      zoom
    }
    locale
    localeOverride
  }
`);

const CURRENT_TENANT = graphql(`
  query CurrentTenant {
    tenant {
      ...TenantFields
    }
  }
`);

export async function getCurrentTenant(): Promise<CurrentTenant> {
  const data = await gql('user-management', CURRENT_TENANT);
  return data.tenant;
}

// The resolved white-labeling applied to the console shell (ADR-038). A null field
// means "inherit the built-in look" for that aspect.
export type TenantBranding = CurrentTenant['branding'];

// Self-service white-labeling of the caller's OWN tenant (requires branding:write).
// A null field CLEARS that override, re-inheriting the operator/code default.
// Returns the tenant with freshly-resolved branding for an immediate cache write.
const SET_TENANT_BRANDING = graphql(`
  mutation SetTenantBranding($input: TenantBrandingInput!) {
    setTenantBranding(input: $input) {
      ...TenantFields
    }
  }
`);

// A branding THEME override to submit: every field optional; null clears that
// override. The logo is managed separately (setTenantLogo / uploadTenantLogo) — a
// client cannot round-trip an object-store logo reference through this full replace,
// so keeping logo here would wipe an uploaded logo on a theme save (ADR-058).
export interface TenantBrandingInput {
  title?: string | null;
  logoMaxHeight?: number | null;
  primary?: string | null;
  background?: string | null;
  foreground?: string | null;
  accent?: string | null;
}

export async function setTenantBranding(input: TenantBrandingInput): Promise<CurrentTenant> {
  const data = await gql('user-management', SET_TENANT_BRANDING, {
    input: {
      title: input.title ?? null,
      logoMaxHeight: input.logoMaxHeight ?? null,
      primary: input.primary ?? null,
      background: input.background ?? null,
      foreground: input.foreground ?? null,
      accent: input.accent ?? null,
    },
  });
  return data.setTenantBranding;
}

// Set the tenant logo to an https URL (or clear it with null) — the Tier-0 path.
// A binary upload goes through uploadTenantLogo instead. Both return the tenant with
// freshly-resolved branding so the caller can write it straight into cache.
const SET_TENANT_LOGO = graphql(`
  mutation SetTenantLogo($logo: String) {
    setTenantLogo(logo: $logo) {
      ...TenantFields
    }
  }
`);

export async function setTenantLogo(logo: string | null): Promise<CurrentTenant> {
  const data = await gql('user-management', SET_TENANT_LOGO, { logo });
  return data.setTenantLogo;
}

// The tenant's EFFECTIVE basemap: its own override folded over the operator default.
// The instance default ships a real tile source, so this normally arrives set — but
// every field may still be null, because an operator can clear it, and the surfaces
// then draw a plain panel.
export type TenantBasemap = CurrentTenant['basemap'];

// Self-service basemap for the caller's OWN tenant (requires basemap:write — NOT
// branding:write, because the tile URL carries the tenant's provider credential).
// Returns the tenant with a freshly-resolved basemap for an immediate cache write.
const SET_TENANT_BASEMAP = graphql(`
  mutation SetTenantBasemap($input: TenantBasemapInput!) {
    setTenantBasemap(input: $input) {
      ...TenantFields
    }
  }
`);

// A basemap override to submit. Every field is optional and this is a FULL REPLACE:
// an omitted field clears that override.
//
// 🔴 `Required<>` on the argument of setTenantBasemap below is the #704 fix applied
// up front: it makes each field mandatory AND strips `undefined`, so a caller that
// forgets one does not compile rather than silently clearing it. Pass an explicit
// null to clear.
export interface TenantBasemapInput {
  tileUrl: string | null;
  attribution: string | null;
  centerLat: number | null;
  centerLon: number | null;
  zoom: number | null;
}

export async function setTenantBasemap(
  input: Required<TenantBasemapInput>,
): Promise<CurrentTenant> {
  const data = await gql('user-management', SET_TENANT_BASEMAP, { input });
  return data.setTenantBasemap;
}

// The tenant's DEFAULT language: its own override folded over the operator's
// `locale.default`. A BCP-47 tag, or null when neither tier sets one.
//
// 🔴 A DEFAULT, not the language in effect. It is rung 2 of four — an explicit user
// choice beats it, it beats the browser's advertised languages, and English catches
// the rest — and the only thing that applies it is applyTenantDefaultLocale, called
// once from TenantProvider. Reading this value anywhere else to decide what language
// something is in would skip rung 1 and re-language a user who has chosen.
export type TenantLocale = CurrentTenant['locale'];

// Self-service default language for the caller's OWN tenant (requires locale:write —
// NOT branding:write, because this re-languages the console for every member who has
// not chosen otherwise). Passing null clears the override, re-inheriting the operator
// default. Returns the tenant with a freshly-resolved locale for an immediate cache
// write.
const SET_TENANT_LOCALE = graphql(`
  mutation SetTenantLocale($locale: String) {
    setTenantLocale(locale: $locale) {
      ...TenantFields
    }
  }
`);

export async function setTenantLocale(locale: string | null): Promise<CurrentTenant> {
  const data = await gql('user-management', SET_TENANT_LOCALE, { locale });
  return data.setTenantLocale;
}

// uploadTenantLogo uploads a raster logo file to the object store (ADR-058 Tier-1)
// and points the tenant's branding_logo at it. It POSTs the raw bytes to the
// authorizing endpoint with the caller's access token (the server sniffs the real
// content type; the Content-Type header is advisory). The response carries the
// read-proxy path for the new logo; callers should refetch the tenant to pick up
// the freshly-resolved branding. Requires branding:write.
export async function uploadTenantLogo(file: File): Promise<{ logo: string }> {
  const token = await resolveAuthToken();
  const res = await fetch('/api/user-management/branding/logo', {
    method: 'POST',
    headers: {
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      'Content-Type': file.type || 'application/octet-stream',
    },
    body: file,
  });
  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new Error(text.trim() || `Logo upload failed (${res.status})`);
  }
  return (await res.json()) as { logo: string };
}

// Describes the identity the caller is signed in as — resolved server-side from
// the access token. Backs the console's user menu (name, falling back to email).

const ME = graphql(`
  query Me {
    me {
      email
      firstName
      lastName
    }
  }
`);

export async function getCurrentUser(): Promise<CurrentUser> {
  const data = await gql('user-management', ME);
  return data.me;
}

// Self-service edit of the signed-in user's display name (email is fixed).

const UPDATE_PROFILE = graphql(`
  mutation UpdateProfile($request: ProfileUpdateRequest!) {
    updateProfile(request: $request) {
      email
      firstName
      lastName
    }
  }
`);

// A partial update on a dedicated input, like every other update on the platform: an
// omitted field is left alone, and a `null` — or an empty string, which is what the form
// sends for a name the user cleared — sets it to empty.
//
// 🔴 THE `?? null` IS DELIBERATE AND IS NOT THE PARTIAL-UPDATE ESCAPE HATCH. This is the
// profile FORM's client: it renders both names, so on save it states both, and a field
// the user emptied has to be sent as something rather than omitted. Passing the request
// through would let a caller omit a key and mean "leave it alone" — correct, but it is a
// capability this one screen has no use for and the coercion here is what keeps
// `firstName: undefined` from silently becoming that.
export async function updateProfile(input: {
  firstName?: string | null;
  lastName?: string | null;
}): Promise<CurrentUser> {
  const data = await gql('user-management', UPDATE_PROFILE, {
    request: { firstName: input.firstName ?? null, lastName: input.lastName ?? null },
  });
  return data.updateProfile;
}

// ── Deployed functional areas ───────────────────────────────────────────
//
// Which areas this instance deployed, so the console can tell "this feature was
// never deployed here" apart from "the server is broken". The ingress emits a
// rule only for enabled areas, so a call to an absent one falls through to the
// SPA's static nginx and returns 405 — a status describing nginx's routing
// rather than the request. Served on the tenant plane AND the admin plane
// (listAdminFunctionalAreas) because the affected surfaces straddle both and
// neither token subsumes the other. See lib/capabilities.tsx.

const FUNCTIONAL_AREAS = graphql(`
  query FunctionalAreas {
    functionalAreas
  }
`);

export async function listFunctionalAreas(): Promise<string[]> {
  const data = await gql('user-management', FUNCTIONAL_AREAS);
  return data.functionalAreas;
}

// ── Entity token masks ──────────────────────────────────────────────────
//
// The operator's token-mask templates, which create forms use to mint a token.
// Served on the tenant plane AND the identity lane (settings.ts) for the same
// reason functionalAreas above is: the create forms straddle both, and neither
// token subsumes the other. A tenant-scoped form holds a session that lasts days
// and an identity token that dies in fifteen minutes with no refresh; an operator
// creating the first tenant holds an identity session and no tenant session at
// all. See lib/token-masks.ts, which picks the lane.

const TOKEN_MASKS = graphql(`
  query TenantTokenMasks {
    tokenMasks
  }
`);

export async function getTenantTokenMasks(): Promise<string> {
  const data = await gql('user-management', TOKEN_MASKS);
  return data.tokenMasks;
}

const STEP_UP = graphql(`
  mutation StepUp($refreshToken: String!, $code: String!) {
    stepUp(refreshToken: $refreshToken, code: $code) {
      accessToken
      refreshToken
      expiresAt
    }
  }
`);

/** Preview: refresh the second factor of the authenticated console session. */
export async function stepUp(refreshToken: string, code: string): Promise<AuthToken> {
  const data = await gql('user-management', STEP_UP, { refreshToken, code });
  return data.stepUp;
}
