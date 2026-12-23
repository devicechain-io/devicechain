// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A tenant's id is a generated UUID that nobody types. The create form makes it BEFORE it
// sends anything and keeps it for this instance and operator, so a reload, or an answer that
// never arrived, resends the same request instead of making a second tenant. The record is
// dropped when the tenant is confirmed or the operator starts a new attempt on purpose.

export interface TenantAttempt {
  token: string;
  /** What was last sent under this id; empty until a send happens. */
  name?: string;
  tierToken?: string;
}

function newUuid(): string {
  const c = globalThis.crypto;
  if (typeof c.randomUUID === 'function') return c.randomUUID();
  // randomUUID exists only in secure contexts; the console may be served over plain http.
  const b = c.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

/** The operator is the identity token's subject; the origin stands for the instance. */
export function attemptKey(identityToken: string | null | undefined): string {
  let operator = 'operator';
  try {
    const payload = identityToken?.split('.')[1];
    if (payload) {
      const json = atob(payload.replace(/-/g, '+').replace(/_/g, '/'));
      const sub = (JSON.parse(json) as { sub?: unknown }).sub;
      if (typeof sub === 'string' && sub) operator = sub;
    }
  } catch {
    // an unreadable token keeps the shared fallback
  }
  return `dc-tenant-create:${window.location.origin}:${operator}`;
}

export function saveAttempt(key: string, attempt: TenantAttempt) {
  try {
    window.localStorage.setItem(key, JSON.stringify(attempt));
  } catch {
    // storage disabled: the attempt lives as long as the page
  }
}

export function clearAttempt(key: string) {
  try {
    window.localStorage.removeItem(key);
  } catch {
    // nothing to clear
  }
}

/** The saved attempt for this key, or a fresh one that is saved before it is returned. */
export function openAttempt(key: string): TenantAttempt {
  try {
    const raw = window.localStorage.getItem(key);
    if (raw) {
      const saved = JSON.parse(raw) as TenantAttempt;
      if (typeof saved.token === 'string' && saved.token) return saved;
    }
  } catch {
    // a damaged record is replaced
  }
  const fresh = { token: newUuid() };
  saveAttempt(key, fresh);
  return fresh;
}

export function newAttempt(key: string): TenantAttempt {
  clearAttempt(key);
  return openAttempt(key);
}
