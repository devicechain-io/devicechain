// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { tenantSessionSignal } from '@/auth/tenantSession';
import { listEvents } from '@/lib/api/event-management';
import {
  DemoError, demoStorageKey, provisionDemo, readDemo, removeDemo, renewDemo, saveDemo,
  type DemoIssue, type DemoRecord, type SetupStep,
} from './resources';
import { DEMO_DURATION, SEND_INTERVAL, demoToken, devices, readings, type DemoNames } from './scenario';

const LOCK = 'devicechain-live-demo';
const READINESS_LIMIT = 60_000;
const REQUEST_TIMEOUT = 4_000;
const emptyView = { status: 'idle' } as const;
type DemoView = {
  status: 'idle' | 'checking' | SetupStep | 'waiting' | 'live' | 'removing' | 'removed' |
    'removedWithKept' | 'ended' | 'noReadings' | DemoIssue;
};
type Action = 'start' | 'resume' | 'remove';

const views = new Map<string, DemoView>();
const listeners = new Set<() => void>();
let revision = 0;
let active: { tenant: string; controller: AbortController; settled: Promise<void> } | undefined;

export const demoRevision = () => revision;
export const demoView = (tenant: string): DemoView => views.get(tenant) ?? emptyView;

function changed() {
  revision++;
  for (const listener of listeners) listener();
}

export function subscribeDemo(listener: () => void) {
  listeners.add(listener);
  // Read again on cross-tab changes. The Web Lock arbitrates all actual writes and sends.
  const onStorage = (event: StorageEvent) => {
    if (event.key === null || event.key.startsWith(demoStorageKey(''))) changed();
  };
  window.addEventListener('storage', onStorage);
  return () => {
    window.removeEventListener('storage', onStorage);
    listeners.delete(listener);
  };
}

function setStatus(tenant: string, status: DemoView['status']) {
  views.set(tenant, { status });
  changed();
}

function delay(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    if (signal.aborted || ms <= 0) { resolve(); return; }
    const finish = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', finish);
      resolve();
    };
    const timer = setTimeout(finish, ms);
    signal.addEventListener('abort', finish, { once: true });
  });
}

function retryAt(header: string | null, now: number): number {
  if (header === null) return now;
  const absolute = /^\d+$/.test(header) ? now + Number(header) * 1_000 : Date.parse(header);
  return Number.isFinite(absolute) ? Math.min(absolute, now + DEMO_DURATION) : now;
}

function readingRequestSlots(signal: AbortSignal) {
  let next = 0;
  return async (due: number, deadline: number) => {
    while (!signal.aborted && Date.now() < deadline) {
      const now = Date.now();
      const slot = Math.min(Math.max(due, next), deadline);
      if (slot <= now) {
        next = now + 1_000;
        return true;
      }
      await delay(slot - now, signal);
    }
    return false;
  };
}

async function sendReadings(
  tenant: string, record: DemoRecord, bearer: string, startedAt: number,
  signal: AbortSignal, save: () => void, requestSlot: ReturnType<typeof readingRequestSlots>,
) {
  const deadline = startedAt + DEMO_DURATION;
  const url = '/api/integrations/' + encodeURIComponent(tenant) + '/' + demoToken(record.id, 'integration');
  while (await requestSlot(record.nextSendAt, deadline)) {
    const now = Date.now();
    if (signal.aborted || now >= deadline) return;
    record.nextSendAt = now + SEND_INTERVAL;
    save();
    let response: Response;
    try {
      response = await fetch(url, {
        method: 'POST', credentials: 'omit', redirect: 'error',
        headers: { Authorization: 'Bearer ' + bearer, 'Content-Type': 'application/json' },
        body: JSON.stringify(readings(record.id, startedAt, now)),
        signal: AbortSignal.any([signal, AbortSignal.timeout(Math.min(REQUEST_TIMEOUT, deadline - now))]),
      });
    } catch {
      // A timed-out batch may have been accepted. Advance to the next sample.
      continue;
    }
    if (signal.aborted) return;
    record.nextSendAt = Math.max(record.nextSendAt, retryAt(response.headers.get('Retry-After'), Date.now()),
      response.status === 429 ? Date.now() + 10_000 : 0);
    save();
    // Rotation can take up to a minute to reach every ingest replica.
    if (response.status >= 400 && response.status < 500 && ![401, 408, 429].includes(response.status)) {
      throw new DemoError('sendFailed');
    }
  }
}

async function waitForReadings(
  record: DemoRecord, signal: AbortSignal, found: () => void, requestSlot: ReturnType<typeof readingRequestSlots>,
) {
  const start = Date.now();
  const deadline = Math.min(start + READINESS_LIMIT, (record.startedAt ?? start) + DEMO_DURATION);
  const tokens = new Set(devices.map((device) => demoToken(record.id, device)));
  // Until the first POST is due, there is nothing new to look for.
  let due = Math.max(start, record.nextSendAt) + 1_000;
  while (await requestSlot(due, deadline)) {
    if (signal.aborted || Date.now() >= deadline) return false;
    const remaining = deadline - Date.now();
    const page = await listEvents({
      pageNumber: 1, pageSize: 100, eventTypes: [2], startTime: new Date(start).toISOString(),
    }, { signal: AbortSignal.any([signal, AbortSignal.timeout(Math.min(REQUEST_TIMEOUT, remaining))]) })
      .catch(() => null);
    if (!signal.aborted && page?.results.some(({ deviceToken }) => tokens.has(deviceToken))) {
      found();
      return true;
    }
    due = Date.now() + 3_000;
  }
  return false;
}

async function emit(tenant: string, record: DemoRecord, bearer: string, signal: AbortSignal, save: () => void) {
  const startedAt = record.startedAt ?? Date.now();
  const sender = new AbortController();
  const lifetime = AbortSignal.any([signal, sender.signal]);
  // The sender and the readiness query share one request slot per second.
  const requestSlot = readingRequestSlots(lifetime);
  record.startedAt = startedAt;
  save();
  setStatus(tenant, 'waiting');
  try {
    const sending = sendReadings(tenant, record, bearer, startedAt, lifetime, save, requestSlot);
    const ready = waitForReadings(record, lifetime, () => {
      record.seen = true;
      save();
      setStatus(tenant, 'live');
    }, requestSlot).then((stored) => {
      if (!stored && !lifetime.aborted) {
        sender.abort();
        setStatus(tenant, Date.now() >= startedAt + DEMO_DURATION ? 'ended' : 'noReadings');
      }
    });
    await Promise.all([sending, ready]);
    if (!lifetime.aborted) setStatus(tenant, 'ended');
  } finally {
    sender.abort();
  }
}

export async function operateDemo(tenant: string, action: Action, names: DemoNames) {
  const session = tenantSessionSignal();
  if (active) {
    if (active.tenant !== tenant || action !== 'remove' ||
        !['waiting', 'live'].includes(demoView(tenant).status)) return;
    active.controller.abort();
    await active.settled;
  }
  if (session.aborted || active) return;
  if (!navigator.locks) {
    setStatus(tenant, 'unsupported');
    return;
  }
  const controller = new AbortController();
  const signal = AbortSignal.any([session, controller.signal]);
  const close = () => controller.abort();
  window.addEventListener('pagehide', close, { once: true });
  setStatus(tenant, 'checking');
  const settled = navigator.locks.request(LOCK, { ifAvailable: true }, async (lock) => {
    if (!lock) throw new DemoError('otherTab');
    signal.throwIfAborted();
    let record: DemoRecord | null;
    try { record = readDemo(tenant); } catch { throw new DemoError('storageUnavailable'); }
    if (action === 'remove') {
      if (!record) { setStatus(tenant, 'removed'); return; }
      setStatus(tenant, 'removing');
      const kept = await removeDemo(record, signal, () => saveDemo(tenant, record));
      signal.throwIfAborted();
      if (record.attempted.length) throw new DemoError('removeFailed');
      saveDemo(tenant, null);
      setStatus(tenant, kept ? 'removedWithKept' : 'removed');
      return;
    }
    if (action === 'start' && record) { setStatus(tenant, 'idle'); return; }
    if (action === 'resume' && (!record?.startedAt || record.removing)) throw new DemoError('resumeFailed');
    if (record?.startedAt && Date.now() >= record.startedAt + DEMO_DURATION) {
      setStatus(tenant, 'ended');
      return;
    }
    record ??= {
      id: crypto.randomUUID().replace(/-/g, ''), attempted: [], startedAt: null,
      seen: false, nextSendAt: 0, removing: false,
    };
    const save = () => saveDemo(tenant, record);
    const bearer = action === 'start'
      ? await provisionDemo(record, names, signal, save, (step) => setStatus(tenant, step))
      : await renewDemo(record, signal);
    signal.throwIfAborted();
    await emit(tenant, record, bearer, signal, save);
  }).catch((error: unknown) => {
    if (!signal.aborted) {
      setStatus(tenant, error instanceof DemoError ? error.issue :
        action === 'start' ? 'setupFailed' : action === 'resume' ? 'resumeFailed' : 'removeFailed');
    }
  }).finally(() => {
    window.removeEventListener('pagehide', close);
    active = undefined;
    if (signal.aborted) setStatus(tenant, 'idle');
  });
  active = { tenant, controller, settled };
  await settled;
}
