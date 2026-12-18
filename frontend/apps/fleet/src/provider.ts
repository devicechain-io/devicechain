// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as api from './contract.generated';

export interface ProviderSession {
  identityToken(): string | undefined;
  readonly binding?: string;
  readonly expires?: number;
  readonly subject?: string;
  readonly error?: 'signIn' | 'unauthorized';
}

export class MemorySession implements ProviderSession {
  constructor(private readonly token?: string) {}

  identityToken() {
    return this.token;
  }
}

// Only a session binding is visible to JS. The browser holds the matching
// HttpOnly cookie and sends it exclusively to the same-origin provider.
export async function browserSession(result: string | null, send = fetch): Promise<ProviderSession> {
  const signedOut = { identityToken: () => undefined };
  const refused = (error: ProviderSession['error']) => ({ ...signedOut, error });
  if (result === 'failed') return refused('signIn');
  try {
    const response = await send('/auth/session', {
      credentials: 'same-origin', redirect: 'error', cache: 'no-store',
    });
    if (response.status === 204 && result !== 'complete') return signedOut;
    if (response.status !== 200) return refused('unauthorized');
    const { binding, expires, subject } = await response.json();
    if (typeof subject !== 'string' || !subject.trim() || typeof binding !== 'string' || !binding.trim() || !Number.isSafeInteger(expires) ||
        expires * 1000 <= Date.now()) return refused('unauthorized');
    return { ...signedOut, binding, expires: expires * 1000, subject };
  } catch {
    return refused('signIn');
  }
}

// Only the provider knows the configured freshness limit. Never promote a raw
// status condition over its verdict, even if an old condition still says True.
export function readiness(instance: api.Instance) {
  if (instance.connected === false) return 'disconnected';
  if (instance.stale === true) return 'stale';
  const age = instance.observationAgeSeconds;
  if (instance.connected !== true || instance.stale !== false ||
      instance.mode === 'pendingLaunch' || !instance.observedAt ||
      !Number.isFinite(Date.parse(instance.observedAt)) ||
      age === undefined || !Number.isSafeInteger(age) || age < 0) return 'unknown';
  if (instance.ready === 'True') return 'ready';
  return instance.ready === 'False' ? 'notReady' : 'unknown';
}

function errorKey(status: number, code?: string, reason?: string) {
  switch (status) {
    case 401: return 'unauthorized';
    case 403: return 'forbidden';
    case 404: return 'notFound';
    case 409: return code === 'StaleBinding' ? 'staleBinding' : 'unavailable';
    case 422:
      if (reason === 'PrereleaseCatalogMismatch') return 'candidate';
      if (code === 'ReleaseCatalogUnavailable') return 'catalog';
      if (code === 'DeclarationCannotBeResolved') return 'declaration';
      return 'unavailable';
    case 501: return 'disabled';
    default: return 'unavailable';
  }
}

export class ProviderError extends Error {
  constructor(readonly key: ReturnType<typeof errorKey> | 'invalidId') {
    super(key);
  }
}

export function segment(value: string) {
  if (!value.trim() || value === '.' || value === '..' || /[/\\]/.test(value)) {
    throw new ProviderError('invalidId');
  }
  return encodeURIComponent(value);
}

export class ProviderClient {
  private readonly base: string;

  constructor(private readonly session: ProviderSession, project: string, private readonly send = fetch) {
    this.base = api.projectPath.replace('{project}', segment(project));
  }

  private async request<T>(
    operation: { method: 'GET' | 'POST'; path: string },
    signal?: AbortSignal,
    options: { id?: string; release?: string; query?: api.ListInstancesQuery; body?: api.PlanAdoptionRequest | api.AcceptAdoptionRequest } = {},
  ): Promise<T> {
    const token = this.session.identityToken();
    const { binding, expires } = this.session;
    if ((!binding && !token) || (expires !== undefined && expires <= Date.now())) {
      throw new ProviderError('unauthorized');
    }
    let path = operation.path;
    if (options.id !== undefined) path = path.replace('{id}', segment(options.id));
    if (options.release !== undefined) path = path.replace('{release}', segment(options.release));
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(options.query ?? {})) {
      if (value !== undefined) query.set(key, String(value));
    }
    const headers = new Headers(binding ? { 'X-Fleet-Session': binding } : { Authorization: 'Bearer ' + token });
    if (options.body) headers.set('Content-Type', 'application/json');
    const send = this.send;
    const response = await send(this.base + path + (query.size ? '?' + query : ''), {
      method: operation.method, headers, signal, credentials: binding ? 'same-origin' : 'omit', redirect: 'error',
      cache: 'no-store', body: JSON.stringify(options.body),
    });
    if (!response.ok) {
      const body = await response.json().catch(() => undefined);
      throw new ProviderError(errorKey(response.status, body?.code, body?.reason));
    }
    if (operation === api.acceptAdoption) {
      if (response.status !== 204) throw new ProviderError('unavailable');
      return undefined as T;
    }
    return response.json();
  }

  listInstances(query: api.ListInstancesQuery, signal?: AbortSignal) {
    return this.request<api.ListInstancesResponse>(api.listInstances, signal, { query });
  }

  getInstance(id: string, signal?: AbortSignal) {
    return this.request<api.GetInstanceResponse>(api.getInstance, signal, { id });
  }

  getCapabilities(id: string, signal?: AbortSignal) {
    return this.request<api.GetCapabilitiesResponse>(api.getCapabilities, signal, { id });
  }

  getReleaseProfiles(release: string, signal?: AbortSignal) {
    return this.request<api.GetReleaseProfilesResponse>(api.getReleaseProfiles, signal, { release });
  }

  acceptAdoption(digest: string, signal?: AbortSignal) {
    return this.request<api.AcceptAdoptionResponse>(api.acceptAdoption, signal, { body: { digest } });
  }

  planAdoption(binding: api.Binding, signal?: AbortSignal) {
    return this.request<api.PlanAdoptionResponse>(api.planAdoption, signal, { body: { action: 'adopt', binding } });
  }
}
