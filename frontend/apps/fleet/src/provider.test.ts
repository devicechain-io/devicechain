// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest';
import { MemorySession, ProviderClient, readiness } from './provider';
import type { Instance } from './contract.generated';

const binding = { clusterId: 'west', enrollmentUid: 'e1', instanceName: 'factory', instanceUid: 'i1' };
const instance: Instance = {
  id: 'one', binding, mode: 'discovered', desiredGeneration: 3, connected: true,
  stale: false, ready: 'True', observationAgeSeconds: 0, observedAt: '2026-12-17T15:00:00Z',
};

describe('provider readiness', () => {
  it('requires current positive evidence, even with a previous True condition', () => {
    expect(readiness(instance)).toBe('ready');
    expect(readiness({ ...instance, ready: 'False' })).toBe('notReady');
    expect(readiness({ ...instance, stale: true })).toBe('stale');
    expect(readiness({ ...instance, connected: false })).toBe('disconnected');
    for (const change of [
      { ready: 'Unknown' as const }, { observationAgeSeconds: undefined },
      { observationAgeSeconds: -1 }, { observedAt: undefined }, { mode: 'pendingLaunch' as const },
    ]) {
      expect(readiness({ ...instance, ...change })).toBe('unknown');
    }
  });
});

const session = new MemorySession('provider-only');

it('scopes every request to its own project and sends credentials only in the header', async () => {
  const send = vi.fn<typeof fetch>().mockImplementation(async () => Response.json({}));
  const a = new ProviderClient(session, 'north & east', send);
  const b = new ProviderClient(session, 'south', send);
  await a.listInstances({ ready: 'Unknown', cluster: 'x/y', after: 'a&b', limit: 25 });
  await b.getInstance('one');
  await a.getCapabilities('one');
  await b.planAdoption(binding);
  await a.getReleaseProfiles('v2+preview');
  const paths = send.mock.calls.map(([url]) => new URL(String(url), 'https://provider.test'));
  expect(paths.map(url => url.pathname)).toEqual([
    '/provider/v1/projects/north%20%26%20east/instances',
    '/provider/v1/projects/south/instances/one',
    '/provider/v1/projects/north%20%26%20east/instances/one/capabilities',
    '/provider/v1/projects/south/instance-plans',
    '/provider/v1/projects/north%20%26%20east/releases/v2%2Bpreview/profiles',
  ]);
  expect(Object.fromEntries(paths[0].searchParams)).toEqual({
    cluster: 'x/y', ready: 'Unknown', after: 'a&b', limit: '25',
  });
  for (const [url, init] of send.mock.calls) {
    expect(String(url)).not.toContain('provider-only');
    expect(init?.credentials).toBe('omit');
    expect(new Headers(init?.headers).get('Authorization')).toBe('Bearer provider-only');
  }
  expect(send.mock.calls[3][1]?.method).toBe('POST');
  expect(JSON.parse(String(send.mock.calls[3][1]?.body))).toEqual({ action: 'adopt', binding });
});

it('rejects ambiguous path segments and missing identity before fetching', async () => {
  const send = vi.fn<typeof fetch>();
  for (const project of ['', '.', '..', '../other', 'x\\y']) {
    expect(() => new ProviderClient(session, project, send)).toThrow();
  }
  const client = new ProviderClient(new MemorySession(), 'north', send);
  await expect(client.listInstances({})).rejects.toMatchObject({ key: 'unauthorized' });
  expect(send).not.toHaveBeenCalled();
});

it.each([
  [401, 'Unauthorized', 'unauthorized'], [403, 'Forbidden', 'forbidden'],
  [404, 'NotFound', 'notFound'], [409, 'StaleBinding', 'staleBinding'],
  [422, 'ReleaseCatalogUnavailable', 'catalog'],
  [422, 'DeclarationCannotBeResolved', 'declaration'],
  [501, 'NotExecutableInThisBuild', 'disabled'], [503, 'InventoryUnavailable', 'unavailable'],
] as const)('maps %i %s to localized feedback', async (status, code, key) => {
  const client = new ProviderClient(session, 'north', async () => Response.json({ code }, { status }));
  await expect(client.planAdoption(binding)).rejects.toMatchObject({ key });
});

it('distinguishes a candidate mismatch from an unknown release', async () => {
  const client = new ProviderClient(session, 'north', async () => Response.json({
    code: 'ReleaseCatalogUnavailable', reason: 'PrereleaseCatalogMismatch', release: 'v2.0.0',
  }, { status: 422 }));
  await expect(client.planAdoption(binding)).rejects.toMatchObject({ key: 'candidate' });
});
