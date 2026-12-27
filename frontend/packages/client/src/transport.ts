// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A tiny GraphQL-over-fetch client, in the spirit of a REST `fetchJson` helper —
// no Apollo. Each DeviceChain functional area serves its own /graphql endpoint;
// `area` selects which one. Requests carry the access-token Bearer when one is
// available (see setAuthTokenGetter); login/refresh run with no token (the
// GraphQL handler lets an absent token through with no tenant).

import type { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
import { GraphQLRequestError, type GraphQLErrorEntry } from './request-error';
import { checkOperation, resetSchemaNegotiation, schemaNegotiationEnabled, SCHEMA_MEDIA_TYPE } from './skew';

export { GraphQLRequestError, type GraphQLErrorEntry };

// DeviceChain functional areas that expose a GraphQL endpoint. An "area" ending in
// `/admin` is a service's instance-scoped admin API (ADR-033), served by that
// service at a second path and authenticated with the identity token rather than a
// tenant access token (see the `identity` request option).
//
// `ai-inference` has no `/admin` sibling here because it has no tenant-facing
// surface a console would call: its data plane serves exactly one mutation, reached
// by event-processing's service token, never by a browser. Its whole console-facing
// surface is the operator provider list (ADR-065).
// Declared as a const array with the type derived from it, rather than as a bare
// union, so the set is enumerable at RUNTIME. That is what lets a test walk every
// member and check it against the deployment catalog the Helm chart uses — a
// union alone erases at compile time, leaving the check to a hand-kept copy of
// this list, which is the drift this whole mechanism exists to prevent.
export const AREAS = [
  'user-management',
  'user-management/admin',
  'user-management/settings',
  'device-management',
  'device-management/admin',
  'event-management',
  'event-management/admin',
  'event-processing',
  'device-state',
  'command-delivery',
  'dashboard-management',
  'outbound-connectors',
  'notification-management',
  'update-management',
  'automation',
  'ai-inference/admin',
  'outbound-connectors/admin',
] as const;

export type Area = (typeof AREAS)[number];

// Relative URL matching the cluster ingress contract: the ingress routes
// https://<host>/api/<area>/graphql to each functional-area service and serves
// the SPA at "/". In `vite dev` the same path is handled by the config proxy.
// 'user-management/admin' resolves to /api/user-management/admin/graphql.
export function areaPath(area: Area): string {
  return `/api/${area}/graphql`;
}

/**
 * The deployed functional area an Area is served by — the segment before the
 * first slash, since a suffix like `/admin` or `/settings` names a PLANE of an
 * area rather than an area of its own.
 *
 * This is the join between an Area (a client-side routing convention) and the
 * area vocabulary the server reports from what the chart actually deployed, so
 * the console can tell "never deployed here" apart from a transport failure.
 * Note it is deliberately many-to-one: `user-management`,
 * `user-management/admin` and `user-management/settings` all key to
 * `user-management`, and the reverse direction does not exist — plenty of
 * deployed areas (event-sources, sparkplug-ingest) have no Area member.
 */
export function areaKey(area: Area): string {
  return area.split('/')[0];
}

// Whether an area is served on an instance-scoped lane that authenticates with the
// IDENTITY token rather than a tenant access token (ADR-033). Those endpoints accept
// nothing else, so the credential follows from the area and is not a per-call
// choice: deriving it here means a new admin call cannot silently ride the tenant
// token and 401 (or, worse, be given a tenant token that some future endpoint
// accepts). Callers may still pass `identity` explicitly; this is the default, not
// an override.
export function isIdentityArea(area: Area): boolean {
  return area.endsWith('/admin') || area.endsWith('/settings');
}

// ── Auth token injection ────────────────────────────────────────────────
//
// A host (e.g. the console's AuthProvider) registers a getter so the client can
// attach a fresh access token — refreshing it first if near expiry — without the
// SDK owning React state or storage.

let tokenGetter: (() => Promise<string | null>) | null = null;

let authSessionGeneration = 0;
const authSessionListeners = new Set<() => void>();

export function getAuthSessionGeneration(): number {
  return authSessionGeneration;
}

export function subscribeAuthSession(listener: () => void): () => void {
  authSessionListeners.add(listener);
  return () => { authSessionListeners.delete(listener); };
}

/** Call when signing in, signing out or switching tenants behind a stable token getter. */
export function invalidateAuthSession(): void {
  authSessionGeneration++;
  resetSchemaNegotiation();
  for (const listener of [...authSessionListeners]) listener();
}

export function setAuthTokenGetter(getter: (() => Promise<string | null>) | null) {
  if (getter === tokenGetter) return;
  tokenGetter = getter;
  invalidateAuthSession();
}

// The identity-token getter feeds the admin API (ADR-033): admin requests carry
// the instance-scoped identity token, not the tenant access token. Registered
// alongside setAuthTokenGetter; selected per request via the `identity` option.
let identityTokenGetter: (() => Promise<string | null>) | null = null;

export function setIdentityTokenGetter(getter: (() => Promise<string | null>) | null) {
  identityTokenGetter = getter;
}

/** Opt-in HTTP 401 recovery. Anonymous requests never invoke these callbacks. */
export interface UnauthorizedHandler {
  /**
   * Return a refreshed token for one replay, or null when recovery is unavailable or was refused
   * (onEnd then runs). Throw when the refresh failed transiently: the request fails with that
   * error and onEnd does not run, so the session is kept.
   */
  refresh: (token: string, identity: boolean) => Promise<string | null>;
  /** Recovery failed or the replay was refused. Only end the session owning this token. */
  onEnd: (error: GraphQLRequestError, token: string, identity: boolean) => void;
}

let unauthorizedHandler: UnauthorizedHandler | null = null;

export function setUnauthorizedHandler(handler: UnauthorizedHandler | null): void {
  unauthorizedHandler = handler;
}

// resolveAuthToken returns the current access token (refreshing via the getter),
// or null. Internal to the SDK — the ws subscribe path (subscribe.ts) reuses it
// so subscriptions authenticate with the same token as queries.
export async function resolveAuthToken(): Promise<string | null> {
  return tokenGetter ? tokenGetter() : null;
}

// ── Errors ──────────────────────────────────────────────────────────────

interface GraphQLResponse<T> {
  data?: T;
  errors?: GraphQLErrorEntry[];
}

export interface RequestOptions {
  /**
   * Checked immediately before each fetch, including schema discovery and 401 replays.
   * Return false to stop this request if its original session has changed.
   */
  ownsSession?: () => boolean;
  /** Skip attaching the Bearer token (login / refresh run unauthenticated). */
  anonymous?: boolean;
  /**
   * Authenticate with the identity token instead of the tenant access token —
   * for the instance-scoped admin API (ADR-033). Ignored when `anonymous`.
   *
   * Rarely needed: an `/admin` or `/settings` area defaults to the identity token
   * already (see isIdentityArea). Pass it only to force the lane for an area whose
   * name does not say so.
   */
  identity?: boolean;
  /**
   * Aborts the request: the fetch (and its body read) is cancelled and the call rejects with a
   * status-0 GraphQLRequestError. A caller that sets a deadline, or leaves the screen that asked,
   * passes one so a hung server cannot hold the call open.
   */
  signal?: AbortSignal;
}

function waitForRequest<T>(pending: Promise<T>, signal: AbortSignal): Promise<T> {
  return new Promise((resolve, reject) => {
    const abort = () => reject(new GraphQLRequestError('Request aborted', 0));
    signal.addEventListener('abort', abort, { once: true });
    if (signal.aborted) abort();
    void pending.then(resolve, reject).finally(() => signal.removeEventListener('abort', abort));
  });
}

// A GraphQL document tagged with its result/variable types — what gql()/subscribe()
// accept. A code-generated `TypedDocumentString` (client preset) satisfies it, and
// so does a hand-authored query string cast to it: the SDK runs in documentMode
// 'string', calling only `toString()` to get the query text, so the phantom result
// (`TResult`) and variable (`TVariables`) generics are all that distinguish them.
// Exported so packages/apps without codegen (dashboards, widgets, the dash app)
// hand-author typed documents against one shared alias instead of re-inlining it.
export type TypedDocument<TResult, TVariables> = DocumentTypeDecoration<TResult, TVariables> & {
  toString(): string;
};

// `document` is a code-generated typed document (a `TypedDocumentString` from the
// GraphQL Code Generator client preset). It implements
// `DocumentTypeDecoration<TResult, TVariables>`, which carries the result and
// variable types as phantom generics, and stringifies (via `toString()`) to the
// raw query text the server expects. The structural `& { toString(): string }`
// keeps this accepting a document from ANY service while still inferring both the
// result (`TResult`) and the variables (`TVariables`).
export async function gql<TResult, TVariables>(
  area: Area,
  document: TypedDocument<TResult, TVariables>,
  ...[variables, options]: TVariables extends Record<string, never>
    ? [variables?: undefined, options?: RequestOptions]
    : [variables: TVariables, options?: RequestOptions]
): Promise<TResult> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' };
  const useIdentity = options?.identity ?? isIdentityArea(area);
  const handler = unauthorizedHandler;
  let token: string | null = null;

  const requestSignal = options?.signal;
  const assertRequest = () => {
    if (requestSignal?.aborted) throw new GraphQLRequestError('Request aborted', 0);
    if (options?.ownsSession && options.ownsSession() !== true) throw new Error('session changed');
  };
  assertRequest();
  if (!options?.anonymous) {
    const getter = useIdentity ? identityTokenGetter : tokenGetter;
    if (getter) {
      const pending = getter();
      token = await (requestSignal ? waitForRequest(pending, requestSignal) : pending);
      if (token) headers['Authorization'] = `Bearer ${token}`;
    }
  }

  const query = document.toString();
  const bodyText = JSON.stringify({ query, variables });
  const sendWith = async (init: RequestInit): Promise<Response> => {
    try {
      return await fetch(areaPath(area), init);
    } catch (err) {
      throw new GraphQLRequestError(err instanceof Error ? err.message : 'Network request failed', 0);
    }
  };
  const send = (): Promise<Response> => {
    assertRequest();
    return sendWith({ method: 'POST', headers: { ...headers }, body: bodyText, ...(requestSignal && { signal: requestSignal }) });
  };

  // One 401 recovery, shared by the operation and (when negotiation is on) the schema discovery
  // that precedes it, so both ride the same refresh-once-then-end policy.
  const recover = async (first: Response, resend: () => Promise<Response>, beforeRefresh?: () => void): Promise<Response> => {
    let res = first;
    if (res.status === 401 && token && handler && !options?.anonymous) {
      beforeRefresh?.();
      const rejectedToken = token;
      // The refresh call must be anonymous, so it cannot recursively recover itself.
      // A refresh that THROWS could not be completed right now (a network failure, a 5xx or a
      // 429): nothing was refused, so the session is kept, onEnd is not called, and this request
      // fails with that error. Only a null (a definitive refusal, or no recovery for this token)
      // or a second 401 ends the session.
      token = await handler.refresh(rejectedToken, useIdentity);
      if (token) {
        headers['Authorization'] = `Bearer ${token}`;
        res = await resend();
      }
      if (res.status === 401) {
        handler.onEnd(
          new GraphQLRequestError('Request failed (401)', 401),
          token ?? rejectedToken,
          useIdentity,
        );
      }
    }
    return res;
  };

  // Negotiation: check the operation against the endpoint's served contract before dispatch.
  // Authenticated requests only; login and refresh keep their stable contract.
  if (schemaNegotiationEnabled() && !options?.anonymous) {
    assertRequest();
    const generation = getAuthSessionGeneration();
    const check = checkOperation(
      areaPath(area),
      async () => {
        const signal = AbortSignal.timeout(15_000);
        const discover = () => {
          // Discovery belongs to the endpoint and session. A card can stop waiting for it.
          if (generation !== getAuthSessionGeneration()) throw new Error('session changed');
          if (!requestSignal) assertRequest();
          return sendWith({ method: 'OPTIONS', headers: { ...headers, Accept: SCHEMA_MEDIA_TYPE }, redirect: 'error', signal });
        };
        const found = await waitForRequest(discover().then((first) => recover(first, discover)), signal);
        if (found.status === 401) throw new GraphQLRequestError('Request failed (401)', 401);
        return found;
      },
      query,
      variables,
      assertRequest,
    );
    await (requestSignal ? waitForRequest(check, requestSignal) : check);
  }

  const response = send().then((first) => recover(first, send, assertRequest));
  const res = await (requestSignal ? waitForRequest(response, requestSignal) : response);

  if (!res.ok) {
    throw new GraphQLRequestError(`Request failed (${res.status})`, res.status);
  }

  const pendingBody = res.json();
  const body = (await (requestSignal ? waitForRequest(pendingBody, requestSignal) : pendingBody)) as GraphQLResponse<TResult>;
  if (body.errors && body.errors.length > 0) {
    const failure = new GraphQLRequestError(body.errors[0].message, res.status, body.errors);
    if (body.data != null) failure.data = body.data;
    throw failure;
  }
  if (body.data === undefined) {
    throw new GraphQLRequestError('Empty GraphQL response', res.status);
  }
  return body.data;
}
