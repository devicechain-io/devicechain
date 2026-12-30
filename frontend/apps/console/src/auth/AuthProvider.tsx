// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n from 'i18next';
import { announceSessionChange, invalidateTenantSession, stopTenantWork, tenantSession } from './tenantSession';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  login as apiLogin,
  verifyMfa as apiVerifyMfa,
  completeSso as apiCompleteSso,
  selectTenant as apiSelectTenant,
  refresh as apiRefresh,
  stepUp as apiStepUp,
  logout as apiLogout,
  getIdentityMemberships as apiIdentityMemberships,
  type IdentityAuth,
} from '@/lib/api/user-management';
import {
  setAuthTokenGetter,
  setIdentityTokenGetter,
  setUnauthorizedHandler,
  createSessionTokens,
  decodeToken,
  isExpired,
  viewerKey,
  type DecodedClaims,
} from '@devicechain/client';
import { acceptInvitation as apiAcceptInvitation } from '@/lib/api/members';
import { useToast } from '@/components/ui/toast';
import { serverErrorCode } from '@/i18n/signInError';

// The access/refresh pair is persisted to localStorage so a reload keeps the
// session. The GraphQL client never reads storage directly: this provider
// registers a token getter (setAuthTokenGetter) that hands out a valid access
// token, transparently refreshing it when it is near expiry.
//
// A second, instance-scoped "identity session" (ADR-033) is persisted alongside
// it: the identity token returned by login(), plus whether the principal is a
// superuser and the tenants it may act in. It authenticates the admin console
// (setIdentityTokenGetter); unlike the tenant session it has no refresh token, so
// it simply expires (the admin console then routes back to login).

const STORAGE_KEY = 'dc-auth';
const IDENTITY_STORAGE_KEY = 'dc-identity';

interface StoredTokens {
  accessToken: string;
  refreshToken: string;
}

interface StoredIdentity {
  identityToken: string;
  superuser: boolean;
  memberships: IdentityAuth['memberships'];
  /** How this identity session was started; absent on a session stored before this was kept. */
  method?: SignInMethod;
}

interface AuthContextValue {
  /** Decoded access-token claims, or null when signed out. */
  claims: DecodedClaims | null;
  isAuthenticated: boolean;
  /** True until the persisted session has been read on first mount. */
  isLoading: boolean;
  /**
   * Authenticate an email/password (ADR-033). Returns the identity token + the
   * tenants the identity may act in, and starts the identity session (used by the
   * admin console); does NOT start a tenant session — call selectTenant with the
   * returned identityToken to do that.
   */
  login: (email: string, password: string) => Promise<IdentityAuth>;
  /**
   * Finish a sign-in that login held for a second factor (it failed with MFA_CHALLENGE):
   * `code` is an authenticator code or a recovery code. Answers and stores exactly what login
   * does, so everything after (selectTenant, refresh, logout) is the same.
   */
  verifyMfa: (challenge: string, code: string) => Promise<IdentityAuth>;
  /** Preview: verify an authenticator code and rotate the tenant session in place. */
  stepUp: (code: string) => Promise<void>;
  /**
   * Replace the identity session with a fresh sign-in the server handed back (turning two-factor
   * authentication on ends every session the account had, and answers the caller's
   * replacement). A tenant session already held is renewed against the new identity so the
   * person carries on where they are; the identity session stays even when that fails.
   */
  adoptIdentity: (auth: IdentityAuth) => Promise<void>;
  /**
   * Drop every local session WITHOUT asking the server to end them, for the moment the server
   * has just ended them itself (two-factor authentication turned off). Sign-out proper is logout.
   */
  forgetSessions: () => void;
  /**
   * Redeem the one-time code a single sign-on returned (with the verifier held since the
   * sign-in began). The result is stored exactly as login's is, so every later step
   * (selectTenant, refresh, logout) is the same for both ways of signing in.
   */
  completeSso: (code: string, verifier: string) => Promise<IdentityAuth>;
  /**
   * Accept an invitation with a new account's password or the identity token of the
   * account it was issued to. Answers what login answers and starts the identity session
   * the same way, so the next step is selectTenant as after any sign-in.
   */
  acceptInvitation: (code: string, proof: { password: string } | { identityToken: string }) => Promise<IdentityAuth>;
  /** Exchange an identity token for a tenant-scoped session. */
  selectTenant: (identityToken: string, tenant: string) => Promise<void>;
  /**
   * Re-read the identity's live memberships (ADR-042 fix) so the tenant picker
   * reflects a membership added/removed mid-session, without a re-login. A no-op
   * when no identity session is held; failures are swallowed (best-effort).
   */
  refreshMemberships: () => Promise<void>;
  /**
   * Sign out: clears the local session at once, then ends the sign-in on the server (so
   * its refresh and identity tokens stop working). The local session is gone even when the
   * server cannot be reached - the user asked to leave - but that failure is logged and
   * shown, not swallowed, because the server-side session is then still open. When the
   * server confirms, and the sign-in came through a connection set to sign people out at
   * the identity provider too, the browser is then sent to the provider's sign-out page.
   */
  logout: () => Promise<void>;

  // ── Identity session (admin console) ──
  /** True while a non-expired identity token is held. */
  isIdentityAuthenticated: boolean;
  /** Whether the authenticated identity holds the superuser system role. */
  superuser: boolean;
  /** The tenants the authenticated identity may act in. */
  memberships: IdentityAuth['memberships'];
  /** The live identity token, or null when the identity session is absent/expired. */
  identityToken: string | null;
  /**
   * How the stored identity session was started, EVEN after its token has lapsed (so the
   * console can say "sign in again" rather than hide what needs a fresh sign-in); null when
   * none is stored or it predates this. Whether the session is usable is identityToken.
   */
  signInMethod: SignInMethod | null;
}

/** How the person signed in: with a password, or through an identity provider. */
export type SignInMethod = 'password' | 'sso';

const AuthContext = createContext<AuthContextValue | null>(null);

function readStored(): StoredTokens | null {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    return raw ? (JSON.parse(raw) as StoredTokens) : null;
  } catch {
    return null;
  }
}

function writeStored(tokens: StoredTokens | null) {
  try {
    if (tokens) window.localStorage.setItem(STORAGE_KEY, JSON.stringify(tokens));
    else window.localStorage.removeItem(STORAGE_KEY);
  } catch {
    // storage disabled / quota — session stays in-memory only
  }
}

function readStoredIdentity(): StoredIdentity | null {
  try {
    const raw = window.localStorage.getItem(IDENTITY_STORAGE_KEY);
    return raw ? (JSON.parse(raw) as StoredIdentity) : null;
  } catch {
    return null;
  }
}

const viewerOf = (tokens: StoredTokens | null) => viewerKey(tokens && decodeToken(tokens.accessToken));

/** True when both tokens name the same person; a missing or undecodable one names nobody. */
function samePerson(a: string | undefined, b: string | undefined): boolean {
  const person = a ? decodeToken(a) : null;
  return !!person && person.username === (b ? decodeToken(b) : null)?.username;
}

function writeStoredIdentity(identity: StoredIdentity | null) {
  try {
    if (identity) window.localStorage.setItem(IDENTITY_STORAGE_KEY, JSON.stringify(identity));
    else window.localStorage.removeItem(IDENTITY_STORAGE_KEY);
  } catch {
    // storage disabled / quota — session stays in-memory only
  }
}

// A one-shot flag set when a session is dropped because it expired (as opposed to
// an explicit sign-out), read once by the login screen so the redirect isn't
// mysterious.
const SESSION_EXPIRED_KEY = 'dc-session-expired';

/**
 * Why a session was dropped: it lapsed, or its tenant started requiring single sign-on
 * (the server refused the refresh with SSO_REQUIRED), which a fresh password sign-in
 * cannot fix, so the login screen says so instead of "your session expired".
 */
export type SessionEndReason = 'expired' | 'ssoRequired' | 'mfaRequired' | 'mfaEnrollmentRequired';

const REASON_FLAG: Record<SessionEndReason, string> = {
  expired: '1',
  ssoRequired: 'sso',
  mfaRequired: 'mfa',
  mfaEnrollmentRequired: 'mfa-enroll',
};

function flagSessionExpired(reason: SessionEndReason = 'expired') {
  try {
    window.sessionStorage.setItem(SESSION_EXPIRED_KEY, REASON_FLAG[reason]);
  } catch {
    // sessionStorage unavailable — the login notice is best-effort
  }
}

export function consumeSessionExpired(): SessionEndReason | null {
  try {
    const v = window.sessionStorage.getItem(SESSION_EXPIRED_KEY);
    const reason = (Object.keys(REASON_FLAG) as SessionEndReason[]).find((r) => REASON_FLAG[r] === v);
    if (reason) {
      window.sessionStorage.removeItem(SESSION_EXPIRED_KEY);
      return reason;
    }
  } catch {
    // ignore
  }
  return null;
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [tokens, setTokens] = useState<StoredTokens | null>(() => readStored());
  const [identity, setIdentity] = useState<StoredIdentity | null>(() => {
    const stored = readStoredIdentity();
    // Drop an expired identity session on load (it has no refresh path).
    return stored && !isExpired(stored.identityToken) ? stored : null;
  });
  const [isLoading, setIsLoading] = useState(true);
  const { toast } = useToast();

  // A ref mirror of tokens so the (stable) token getter always sees the latest
  // pair without being re-created on every refresh.
  const tokensRef = useRef<StoredTokens | null>(tokens);
  tokensRef.current = tokens;

  // A ref mirror of the identity session, for the (stable) identity-token getter.
  const identityRef = useRef<StoredIdentity | null>(identity);
  identityRef.current = identity;

  const applyTokens = useCallback((next: StoredTokens | null) => {
    tokensRef.current = next;
    if (!next) invalidateTenantSession();
    setTokens(next);
    writeStored(next);
  }, []);

  const applyIdentity = useCallback((next: StoredIdentity | null) => {
    if (next?.identityToken !== identityRef.current?.identityToken) announceSessionChange();
    identityRef.current = next;
    setIdentity(next);
    writeStoredIdentity(next);
  }, []);

  // expireTenant / expireIdentity drop a session that can no longer be sustained
  // (the refresh call failed, or a no-refresh identity token lapsed) and flag the
  // cause for the login screen. Clearing the session state flips the route guards,
  // which redirect to /login — instead of leaving a dead session in place to fire
  // failing requests and render a raw error.
  const expireTenant = useCallback((reason: SessionEndReason = 'expired') => {
    // 🔴 Only forget the pair that is actually being expired. Another tab shares this storage:
    // when it has since replaced the pair (it just turned two-factor on, which ends every
    // other session and swaps in a fresh one), this tab's failed refresh of the OLD pair must
    // not delete the new one. The newer pair is adopted instead, in memory, only when both
    // access tokens decode to the same tenant and username, and is judged on its own at its
    // next refresh. A different or undecodable identity ends only this tab's session.
    const stored = readStored();
    const mine = tokensRef.current;
    if (stored && mine && stored.refreshToken !== mine.refreshToken) {
      const storedClaims = decodeToken(stored.accessToken);
      const mineClaims = decodeToken(mine.accessToken);
      if (
        storedClaims && mineClaims &&
        storedClaims.tenant === mineClaims.tenant &&
        storedClaims.username === mineClaims.username
      ) {
        tokensRef.current = stored;
        invalidateTenantSession();
        setTokens(stored);
        return;
      }
      flagSessionExpired(reason);
      tokensRef.current = null;
      invalidateTenantSession();
      setTokens(null);
      return;
    }
    flagSessionExpired(reason);
    applyTokens(null);
  }, [applyTokens]);

  const session = useMemo(
    () =>
      createSessionTokens({
        read: () => tokensRef.current,
        apply: (pair) => {
          const previous = tokensRef.current;
          applyTokens(pair);
          // A refresh can bring other rights. What was read under the old ones must go.
          if (viewerOf(previous) !== viewerOf(pair)) invalidateTenantSession();
        },
        refresh: async (refreshToken) => {
          const pair = await apiRefresh(refreshToken);
          return { accessToken: pair.accessToken, refreshToken: pair.refreshToken };
        },
        // An expired access token whose refresh failed transiently fails the request with the
        // outage rather than sending it without a token; the 401 handler and the subscription
        // reconnect both read that error as transient and keep the session.
        transientRefreshErrors: 'throw',
        onEnd: (err) => {
          const code = err !== undefined ? serverErrorCode(err) : undefined;
          expireTenant(
            code === 'SSO_REQUIRED'
              ? 'ssoRequired'
              : code === 'MFA_REQUIRED'
                ? 'mfaRequired'
                : code === 'MFA_ENROLLMENT_REQUIRED'
                  ? 'mfaEnrollmentRequired'
                  : 'expired',
          );
        },
      }),
    [applyTokens, expireTenant],
  );

  // Another tab changed the stored session. 🔴 Storage is the other tab's here: follow it in
  // memory only, and never write it back.
  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      if (event.key !== null && event.key !== STORAGE_KEY && event.key !== IDENTITY_STORAGE_KEY) return;
      const mine = tokensRef.current;
      const stored = readStored();
      if (mine) {
        const same = samePerson(mine.accessToken, stored?.accessToken);
        if (same && decodeToken(mine.accessToken)?.tenant !== decodeToken(stored!.accessToken)?.tenant) {
          // The same person opened another tenant there; this tab stays in its own.
          stopTenantWork();
        } else if (!same || viewerOf(mine) !== viewerOf(stored)) {
          // Signed out or someone else: this tab's session ends. The same person with other
          // rights: this tab takes the pair that carries them.
          session.reset();
          tokensRef.current = same ? stored : null;
          invalidateTenantSession();
          setTokens(tokensRef.current);
        }
      }
      const identity = identityRef.current;
      if (identity && !samePerson(identity.identityToken, readStoredIdentity()?.identityToken)) {
        announceSessionChange();
        identityRef.current = null;
        setIdentity(null);
      }
    };
    window.addEventListener('storage', onStorage);
    return () => window.removeEventListener('storage', onStorage);
  }, [session]);

  const stepUp = useCallback(async (code: string) => {
    // Step-up SPENDS the refresh token, as a refresh does, and the server honours only one use
    // of it. 🔴 Waiting for an ordinary refresh first was not enough: a forced refresh after a
    // 401 starts while the access token is still valid, so it could spend the same token
    // alongside step-up, and the loser's refusal signed the user out after a correct code. The
    // session coordinator runs the step-up as the one in-flight use: it waits out a refresh
    // already running, every refresh asked for meanwhile takes the step-up's pair, and a
    // sign-out or tenant switch while the dialog was waiting still wins (the pair is dropped,
    // 'session changed').
    await session.exchange(async (refreshToken) => {
      const pair = await apiStepUp(refreshToken, code);
      return { accessToken: pair.accessToken, refreshToken: pair.refreshToken };
    });
  }, [session]);

  const logout = useCallback(async () => {
    // Both tokens name the same sign-in when they came from one login; send each that is
    // held, so a stale tenant session left over from an earlier login is ended too.
    const held = [tokensRef.current?.refreshToken, identityRef.current?.identityToken].filter(
      (t): t is string => !!t,
    );
    // Forget the tokens before asking the server so they are gone even if the user
    // closes the tab while the request is still in flight.
    session.reset();
    applyTokens(null);
    applyIdentity(null);
    let providerSignOut: string | null = null;
    try {
      providerSignOut = await apiLogout(held);
    } catch (err) {
      console.error('Sign-out: the server did not confirm the session ended', err);
      toast(i18n.t('login:signOutFailed'), 'error');
      return;
    }
    // Only once the server has confirmed the sign-out here: send the browser to the
    // provider to end the session there too. It comes back to the sign-in page.
    if (providerSignOut) window.location.assign(providerSignOut);
  }, [applyTokens, applyIdentity, session, toast]);

  const expireIdentity = useCallback(() => {
    flagSessionExpired();
    applyIdentity(null);
  }, [applyIdentity]);

  // Hands the GraphQL client a usable access token, refreshing first if the
  // current one is near expiry. If the refresh token itself has lapsed (long
  // inactivity) or the server refuses the refresh, the tenant session is expired
  // cleanly and the caller gets null (the route guard then redirects to login). A
  // refresh that could not reach the server keeps the session: the caller gets the
  // still-valid token, or once it has expired the request fails with that outage. The
  // refresh lifecycle (skew, one shared in-flight refresh, dropping a result for a
  // replaced session) is @devicechain/client's createSessionTokens; this only
  // supplies where the pair lives and what happens when the session ends.
  const getToken = session.getAccessToken;

  // Hands the admin client the identity token while it is still valid. Identity
  // tokens have no refresh path, so an expired one expires the identity session —
  // which routes the admin console back to login — and returns null.
  const getIdentityToken = useCallback(async (): Promise<string | null> => {
    const current = identityRef.current;
    if (!current) return null;
    if (isExpired(current.identityToken, 0)) {
      expireIdentity();
      return null;
    }
    return current.identityToken;
  }, [expireIdentity]);

  // Register the getters with the client, and mark loading complete.
  useEffect(() => {
    setAuthTokenGetter(getToken);
    setIdentityTokenGetter(getIdentityToken);
    setUnauthorizedHandler({
      refresh: (token, identity) => identity ? Promise.resolve(null) : session.forceRefresh(token),
      onEnd: (_err, token, identity) => {
        if (identity) {
          if (identityRef.current?.identityToken === token) expireIdentity();
        } else if (tokensRef.current?.accessToken === token) {
          expireTenant();
        }
      },
    });
    setIsLoading(false);
    return () => {
      invalidateTenantSession();
      setAuthTokenGetter(null);
      setIdentityTokenGetter(null);
      setUnauthorizedHandler(null);
    };
  }, [getToken, getIdentityToken, session, expireIdentity, expireTenant]);

  // Step 1: authenticate the identity and start the identity session (used by the
  // admin console). A tenant session is not started until a tenant is selected.
  const login = useCallback(
    async (email: string, password: string) => {
      const auth = await apiLogin(email, password);
      applyIdentity({
        identityToken: auth.identityToken,
        method: 'password',
        superuser: auth.superuser,
        memberships: auth.memberships,
      });
      return auth;
    },
    [applyIdentity],
  );

  // A held sign-in finishes with the code: the result is stored exactly as login's is.
  const verifyMfa = useCallback(
    async (challenge: string, code: string) => {
      const auth = await apiVerifyMfa(challenge, code);
      applyIdentity({
        identityToken: auth.identityToken,
        method: 'password',
        superuser: auth.superuser,
        memberships: auth.memberships,
      });
      return auth;
    },
    [applyIdentity],
  );

  // Single sign-on's step 1: the code from the provider's return replaces the password.
  const completeSso = useCallback(
    async (code: string, verifier: string) => {
      const auth = await apiCompleteSso(code, verifier);
      applyIdentity({
        identityToken: auth.identityToken,
        method: 'sso',
        superuser: auth.superuser,
        memberships: auth.memberships,
      });
      return auth;
    },
    [applyIdentity],
  );

  // An accepted invitation answers exactly what login answers. With a password it is a
  // password sign-in; with an identity token it continues the session that token came
  // from, single sign-on included, so the way that session started is kept.
  const acceptInvitation = useCallback(
    async (code: string, proof: { password: string } | { identityToken: string }) => {
      const auth = await apiAcceptInvitation(code, proof);
      applyIdentity({
        identityToken: auth.identityToken,
        method: 'password' in proof ? 'password' : (identityRef.current?.method ?? 'password'),
        superuser: auth.superuser,
        memberships: auth.memberships,
      });
      return auth;
    },
    [applyIdentity],
  );

  // Step 2: exchange the identity token for a tenant-scoped session pair.
  // The tenant picker can remount while a previous exchange is still in flight.
  const selectionGeneration = useRef(0);
  const selectTenant = useCallback(
    async (identityToken: string, tenant: string) => {
      const generation = ++selectionGeneration.current;
      const owner = tenantSession;
      const pair = await apiSelectTenant(identityToken, tenant);
      if (
        generation !== selectionGeneration.current ||
        owner !== tenantSession ||
        identityRef.current?.identityToken !== identityToken
      ) {
        throw new Error('session changed');
      }
      applyTokens({ accessToken: pair.accessToken, refreshToken: pair.refreshToken });
      invalidateTenantSession();
    },
    [applyTokens],
  );

  // Re-read live memberships for the current identity session and replace the
  // cached login snapshot, so a membership added/removed elsewhere (the admin
  // console) shows in the tenant picker without a re-login. Best-effort: a
  // missing session or a failed call leaves the current snapshot untouched.
  const refreshMemberships = useCallback(async () => {
    const current = identityRef.current;
    if (!current || isExpired(current.identityToken, 0)) return;
    try {
      const memberships = await apiIdentityMemberships(current.identityToken);
      applyIdentity({ ...current, memberships });
    } catch {
      // best-effort — keep the existing snapshot
    }
  }, [applyIdentity]);

  // Turning two-factor on rotates the account's session epoch: the identity token that enrolled
  // and the tenant session beside it both stop working, and the server hands back a fresh
  // identity. Swap it in, then re-enter the tenant the person was in so they are not thrown out
  // at the next refresh.
  const adoptIdentity = useCallback(
    async (auth: IdentityAuth) => {
      const tenant = decodeToken(tokensRef.current?.accessToken ?? '')?.tenant ?? null;
      applyIdentity({
        identityToken: auth.identityToken,
        method: 'password',
        superuser: auth.superuser,
        memberships: auth.memberships,
      });
      if (tenant) {
        try {
          await selectTenant(auth.identityToken, tenant);
        } catch {
          // The old tenant session ends on its own at its next refresh; the identity
          // session above is already the fresh one, so signing in again is one step away.
        }
      }
    },
    [applyIdentity, selectTenant],
  );

  const forgetSessions = useCallback(() => {
    session.reset();
    applyTokens(null);
    applyIdentity(null);
  }, [session, applyTokens, applyIdentity]);

  const claims = useMemo(
    () => (tokens ? decodeToken(tokens.accessToken) : null),
    [tokens],
  );

  // A session counts as authenticated only while it can still be sustained: the
  // tenant session until its refresh token lapses (the short-lived access token is
  // refreshed transparently), the identity session until its non-refreshable token
  // expires. The route guards read these, so an expired session redirects to login
  // rather than rendering pages whose requests will fail.
  const sessionAlive = tokens !== null && !isExpired(tokens.refreshToken, 0);
  const identityAlive = identity !== null && !isExpired(identity.identityToken, 0);

  const value = useMemo<AuthContextValue>(
    () => ({
      claims,
      isAuthenticated: sessionAlive,
      isLoading,
      login,
      verifyMfa,
      stepUp,
      adoptIdentity,
      forgetSessions,
      completeSso,
      acceptInvitation,
      selectTenant,
      refreshMemberships,
      logout,
      isIdentityAuthenticated: identityAlive,
      superuser: identityAlive && (identity?.superuser ?? false),
      memberships: identity?.memberships ?? [],
      identityToken: identityAlive ? (identity?.identityToken ?? null) : null,
      signInMethod: identity?.method ?? null,
    }),
    [
      claims,
      sessionAlive,
      identityAlive,
      isLoading,
      login,
      verifyMfa,
      stepUp,
      adoptIdentity,
      forgetSessions,
      completeSso,
      acceptInvitation,
      selectTenant,
      refreshMemberships,
      logout,
      identity,
    ],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used within an AuthProvider');
  return ctx;
}
