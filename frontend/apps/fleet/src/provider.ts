// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as api from './contract.generated';

export interface ProviderSession {
  identityToken(): string | undefined;
  readonly external?: boolean;
  readonly issuerError?: string;
  readonly binding?: string;
  readonly expires?: number;
  readonly subject?: string;
  readonly error?: 'signIn' | 'unauthorized' | 'unavailable';
  refuse?(error: 'unauthorized' | 'unavailable'): void;
  subscribe?(listener: () => void): () => void;
}

export class MemorySession implements ProviderSession {
  constructor(private readonly token?: string) {}

  identityToken() {
    return this.token;
  }
}

// Only a session binding is visible to JS. The browser holds the matching
// HttpOnly cookie and sends it exclusively to the same-origin provider.
export async function browserSession(result: string | null, send = fetch, issuerError?: string | null): Promise<ProviderSession> {
  const signedOut = { identityToken: () => undefined, external: false };
  const refused = (error: ProviderSession['error']) => ({ ...signedOut, error });
  try {
    const response = await send('/auth/session', {
      credentials: 'same-origin', redirect: 'error', cache: 'no-store',
    });
    signedOut.external = response.headers.get('X-Fleet-External') === 'true';
    if (response.status === 503) return refused('unavailable');
    if (response.status !== 200 && result === 'failed') {
      if (signedOut.external && issuerError && /^[a-z_]{1,48}$/.test(issuerError)) {
        return { ...refused('signIn'), issuerError };
      }
      return refused('signIn');
    }
    if (response.status === 204 && result !== 'complete') return signedOut;
    if (response.status !== 200) return refused(response.status === 401 ? 'unauthorized' : 'signIn');
    const { binding, expires, subject } = await response.json();
    if (typeof subject !== 'string' || !subject.trim() || typeof binding !== 'string' || !binding.trim() || !Number.isSafeInteger(expires) ||
        expires * 1000 <= Date.now()) return refused('unauthorized');
    const listeners = new Set<() => void>();
    let error: ProviderSession['error'];
    return {
      ...signedOut,
      get error() { return error; },
      get binding() { return error === 'unauthorized' ? undefined : binding; },
      get subject() { return error === 'unauthorized' ? undefined : subject; },
      expires: expires * 1000,
      refuse(reason) {
        if (error === 'unauthorized') return;
        error = reason;
        listeners.forEach(listener => listener());
      },
      subscribe(listener) {
        listeners.add(listener);
        return () => listeners.delete(listener);
      },
    };
  } catch {
    return refused('unavailable');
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
  // code and problems are the provider's own answer, for a page that explains it.
  constructor(readonly key: ReturnType<typeof errorKey> | 'invalidId', readonly code?: string, readonly problems: api.Problem[] = []) {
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
    options: { id?: string; release?: string; operation?: string; query?: object; body?: object } = {},
  ): Promise<T> {
    const token = this.session.identityToken();
    const { binding, expires } = this.session;
    if (this.session.error === 'unavailable') throw new ProviderError('unavailable');
    if ((binding && token) || (!binding && !token) || (expires !== undefined && expires <= Date.now())) {
      throw new ProviderError('unauthorized');
    }
    let path = operation.path;
    if (options.id !== undefined) path = path.replace('{id}', segment(options.id));
    if (options.release !== undefined) path = path.replace('{release}', segment(options.release));
    if (options.operation !== undefined) path = path.replace('{operation}', segment(options.operation));
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(options.query ?? {})) {
      for (const item of Array.isArray(value) ? value : [value]) {
        if (item !== undefined) query.append(key, String(item));
      }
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
      if (response.status === 401) this.session.refuse?.('unauthorized');
      if (response.status === 503 && body?.code === 'StandingUnavailable') this.session.refuse?.('unavailable');
      throw new ProviderError(errorKey(response.status, body?.code, body?.reason), body?.code, body?.problems);
    }
    if (operation === api.acceptAdoption || operation === api.confirmManagement) {
      if (response.status !== 204) throw new ProviderError('unavailable');
      return undefined as T;
    }
    return (operation === api.exportUsage ? response.text() : response.json()) as Promise<T>;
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

  getUsageMonth(query: api.GetUsageMonthQuery, signal?: AbortSignal) {
    return this.request<api.GetUsageMonthResponse>(api.getUsageMonth, signal, { query });
  }

  listUsageTenants(query: api.ListUsageTenantsQuery, signal?: AbortSignal) {
    return this.request<api.ListUsageTenantsResponse>(api.listUsageTenants, signal, { query });
  }

  getUsageTenant(query: api.GetUsageTenantQuery, signal?: AbortSignal) {
    return this.request<api.GetUsageTenantResponse>(api.getUsageTenant, signal, { query });
  }

  exportUsage(query: api.ExportUsageQuery, signal?: AbortSignal) {
    return this.request<api.ExportUsageResponse>(api.exportUsage, signal, { query });
  }

  listPlacements(query: api.ListPlacementsQuery, signal?: AbortSignal) {
    return this.request<api.ListPlacementsResponse>(api.listPlacements, signal, { query });
  }

  getPlacement(id: string, signal?: AbortSignal) {
    return this.request<api.GetPlacementResponse>(api.getPlacement, signal, { id });
  }

  reservePlacement(body: api.ReservePlacementRequest) {
    return this.request<api.ReservePlacementResponse>(api.reservePlacement, undefined, { body });
  }

  confirmPlacement(body: api.ConfirmPlacementRequest) {
    return this.request<api.ConfirmPlacementResponse>(api.confirmPlacement, undefined, { body });
  }

  endPlacement(id: string, kind: 'retire' | 'abandon') {
    return this.request<api.Placement>(kind === 'retire' ? api.retirePlacement : api.abandonPlacement, undefined, { id });
  }

  acceptAdoption(digest: string, signal?: AbortSignal) {
    return this.request<api.AcceptAdoptionResponse>(api.acceptAdoption, signal, { body: { digest } });
  }

  getManagement(id: string, signal?: AbortSignal) {
    return this.request<api.GetManagementResponse>(api.getManagement, signal, { id });
  }

  confirmManagement(id: string, digest: string) {
    return this.request<api.ConfirmManagementResponse>(api.confirmManagement, undefined, { id, body: { digest } });
  }

  preflight(id: string, query: api.PreflightOperationQuery, signal?: AbortSignal) {
    return this.request<api.PreflightOperationResponse>(api.preflightOperation, signal, { id, query });
  }

  listOperations(id: string, signal?: AbortSignal) {
    return this.request<api.ListOperationsResponse>(api.listOperations, signal, { id });
  }

  requestOperation(id: string, body: api.RunInstanceOperationRequest) {
    return this.request<api.RunInstanceOperationResponse>(api.runInstanceOperation, undefined, { id, body });
  }

  approveOperation(id: string, operation: string, body: api.ApproveOperationRequest) {
    return this.request<api.ApproveOperationResponse>(api.approveOperation, undefined, { id, operation, body });
  }

  cancelOperation(id: string, operation: string) {
    return this.request<api.CancelOperationResponse>(api.cancelOperation, undefined, { id, operation });
  }

  closeOperation(id: string, operation: string) {
    return this.request<api.CloseOperationResponse>(api.closeOperation, undefined, { id, operation });
  }

  planAdoption(binding: api.Binding, signal?: AbortSignal) {
    return this.request<api.PlanAdoptionResponse>(api.planAdoption, signal, { body: { action: 'adopt', binding } });
  }
}
