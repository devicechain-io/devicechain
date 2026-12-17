// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as api from './contract.generated';

export interface ProviderSession {
  identityToken(): string | undefined;
}

export class MemorySession implements ProviderSession {
  constructor(private readonly token?: string) {}

  identityToken() {
    return this.token;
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

function errorKey(status: number, code?: string) {
  switch (status) {
    case 401: return 'unauthorized';
    case 403: return 'forbidden';
    case 404: return 'notFound';
    case 409: return code === 'StaleBinding' ? 'staleBinding' : 'unavailable';
    case 422:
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
    options: { id?: string; release?: string; query?: api.ListInstancesQuery; body?: api.PlanAdoptionRequest } = {},
  ): Promise<T> {
    const token = this.session.identityToken();
    if (!token) throw new ProviderError('unauthorized');
    let path = operation.path;
    if (options.id !== undefined) path = path.replace('{id}', segment(options.id));
    if (options.release !== undefined) path = path.replace('{release}', segment(options.release));
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(options.query ?? {})) {
      if (value !== undefined) query.set(key, String(value));
    }
    const headers = new Headers({ Authorization: 'Bearer ' + token });
    if (options.body) headers.set('Content-Type', 'application/json');
    const send = this.send;
    const response = await send(this.base + path + (query.size ? '?' + query : ''), {
      method: operation.method, headers, signal, credentials: 'omit', redirect: 'error',
      cache: 'no-store', body: JSON.stringify(options.body),
    });
    if (!response.ok) {
      const body = await response.json().catch(() => undefined);
      throw new ProviderError(errorKey(response.status, body?.code));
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

  planAdoption(binding: api.Binding, signal?: AbortSignal) {
    return this.request<api.PlanAdoptionResponse>(api.planAdoption, signal, { body: { action: 'adopt', binding } });
  }
}
