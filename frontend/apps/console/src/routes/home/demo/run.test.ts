// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { URL } from 'node:url';
import { buildSchema, parse, validate } from 'graphql';
import { GraphQLRequestError } from '@devicechain/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { invalidateTenantSession } from '@/auth/tenantSession';
import en from '@/i18n/locales/en/home.json';
import { demoStorageKey, readDemo, saveDemo } from './resources';
import { demoView, operateDemo } from './run';
import { alarmRule, demoMarker, demoToken, devices, readings } from './scenario';

const gql = vi.hoisted(() => vi.fn());
vi.mock('@devicechain/client', async (original) => ({
  ...await original<typeof import('@devicechain/client')>(), gql,
}));

const names = {
  dashboard: en.demoNames_dashboard, profile: en.demoNames_profile, type: en.demoNames_type,
  rule: en.demoNames_rule, integration: en.demoNames_integration, sensor: (n: number) => 'Demo sensor ' + n,
  temperature: en.demoNames_temperature, door: en.demoNames_door, picker: en.demoNames_picker,
  temperatureTrend: en.demoNames_temperatureTrend, doorTrend: en.demoNames_doorTrend, alarms: en.demoNames_alarms,
};

const areaNames = ['device-management', 'event-management', 'dashboard-management'];
const schemas = new Map(areaNames.map((area) => [area, buildSchema(readFileSync(
  new URL('../../../../public/published-sdl/' + area + '.graphql', import.meta.url), 'utf8',
))]));
type Row = {
  token: string; name?: string; description?: string; definition?: string; deviceTypeTokens?: string[];
  enabled?: boolean;
};
const objects = new Map<string, Row>();
const types = new Map<string, string>();
const calls: string[] = [];
const poster = vi.fn();
let registryOccupied: boolean;
let fail: string | undefined;
let stored: string | undefined;

function page(results: unknown[]) {
  return { results, pagination: { totalRecords: results.length } };
}

function insert(type: string, row: Row) {
  objects.set(row.token, row);
  types.set(row.token, type);
}

function rows(type: string) {
  return [...objects.values()].filter((row) => types.get(row.token) === type);
}

function adapter(area: string, document: { toString: () => string }, variables: {
  request?: Row; token?: string; tokens?: string[]; rows?: Row[];
}) {
  const source = document.toString();
  // Validate the actual documents the console sends, against the public artifacts.
  const schema = schemas.get(area);
  if (!schema) throw new Error('Missing published schema for ' + area);
  expect(validate(schema, parse(source))).toEqual([]);
  const name = /(?:query|mutation) (\w+)/.exec(source)?.[1];
  if (!name) throw new Error(source);
  calls.push(name);
  if (fail === name) throw new GraphQLRequestError('private response text', 200, [
    { message: 'private response text', extensions: { code: 'LIMIT_EXCEEDED' } },
  ]);
  const token = variables.token ?? variables.tokens?.[0] ?? '';
  const byToken = objects.get(token) ?? null;
  switch (name) {
    case 'Devices': return { devices: page(registryOccupied ? [{}] : rows('Device')) };
    case 'DeviceByToken': return { devicesByToken: byToken ? [byToken] : [] };
    case 'DeviceTypeByToken': return { deviceTypesByToken: byToken ? [byToken] : [] };
    case 'DeviceProfileByToken': return { deviceProfilesByToken: byToken ? [byToken] : [] };
    case 'DetectionRules': return { detectionRules: page(rows('DetectionRule')) };
    case 'MetricDefinitions': return { metricDefinitions: page(rows('MetricDefinition')) };
    case 'CommandDefinitions': return { commandDefinitions: page([]) };
    case 'Dashboard': return { dashboard: byToken };
    case 'IntegrationByToken':
      return { integration: byToken && {
        ...byToken,
        deviceTypes: byToken.deviceTypeTokens?.map((type) => ({ token: type })),
      } };
    case 'PublishDeviceProfile': return { publishDeviceProfile: { version: 1 } };
    case 'PublishDashboard': return { publishDashboard: { version: { version: 1 }, dashboard: { updatedAt: null } } };
    case 'RotateIntegrationToken': return { rotateIntegrationToken: { issuedToken: 'rotated-test-bearer' } };
    case 'Events': return { events: page(stored ? [{ deviceToken: stored }] : []) };
    case 'ImportDevices':
      return { importDevices: { rows: variables.rows?.map((row) => {
        insert('Device', row);
        return { outcome: 'CREATED', token: row.token };
      }) } };
    default: {
      const field = name[0].toLowerCase() + name.slice(1);
      if (name.startsWith('Delete')) return { [field]: objects.delete(token) };
      if (name.startsWith('Create') && variables.request) {
        insert(name.slice('Create'.length), variables.request);
        return {
          [field]: name === 'CreateIntegration'
            ? { integration: variables.request, issuedToken: 'test-bearer' }
            : variables.request,
        };
      }
      throw new Error('Unhandled operation ' + name);
    }
  }
}

beforeEach(() => {
  vi.useFakeTimers();
  localStorage.clear();
  calls.length = 0;
  objects.clear();
  types.clear();
  registryOccupied = false;
  fail = undefined;
  stored = undefined;
  gql.mockReset().mockImplementation(adapter);
  poster.mockReset().mockResolvedValue(new Response(null, { status: 202 }));
  vi.stubGlobal('fetch', poster);
  const locks = { held: false, request: async (_name: string, _options: unknown, work: (lock: object | null) => Promise<void>) => {
    if (locks.held) return work(null);
    locks.held = true;
    try { await work({}); } finally { locks.held = false; }
  } };
  vi.stubGlobal('navigator', { locks });
});

afterEach(async () => {
  invalidateTenantSession();
  await vi.runOnlyPendingTimersAsync();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it('waits for a stored demo reading, sends one scoped batch, and stops on session change', async () => {
  const running = operateDemo('live', 'start', names);
  await vi.advanceTimersByTimeAsync(1_000);
  const record = readDemo('live')!;
  expect(demoView('live').status).toBe('waiting');
  expect(poster).toHaveBeenCalledTimes(1);
  const [path, request] = poster.mock.calls[0] as [string, RequestInit];
  expect(path).toBe('/api/integrations/live/' + demoToken(record.id, 'integration'));
  expect(request.headers).toMatchObject({ Authorization: 'Bearer test-bearer' });
  const batch = JSON.parse(request.body as string);
  expect(batch).toHaveLength(12);
  expect(batch[0]).toMatchObject({ id: demoToken(record.id, devices[0]), door: false });
  expect(Object.keys(batch[0]).sort()).toEqual(['door', 'id', 'temperature', 'ts']);
  expect(localStorage.getItem(demoStorageKey('live'))).not.toContain('test-bearer');
  expect(sessionStorage.length).toBe(0);
  expect(objects.get(demoToken(record.id, 'integration'))?.deviceTypeTokens).toEqual([demoToken(record.id, 'type')]);
  stored = 'customer-reading';
  await vi.advanceTimersByTimeAsync(3_000);
  expect(demoView('live').status).toBe('waiting');
  stored = demoToken(record.id, devices[11]);
  await vi.advanceTimersByTimeAsync(3_000);
  expect(readDemo('live')?.seen).toBe(true);
  expect(demoView('live').status).toBe('live');
  invalidateTenantSession();
  await running;
  expect(demoView('live').status).toBe('idle');
  const count = poster.mock.calls.length;
  await vi.advanceTimersByTimeAsync(30_000);
  expect(poster).toHaveBeenCalledTimes(count);
});

it('reports a minute of accepted batches without stored readings and spaces sends and polls apart', async () => {
  const times: number[] = [];
  poster.mockImplementation(async () => {
    times.push(Date.now());
    return new Response(null, { status: 202 });
  });
  gql.mockImplementation((...args: Parameters<typeof adapter>) => {
    if (String(args[1]).includes('query Events(')) times.push(Date.now());
    return adapter(...args);
  });
  const run = operateDemo('no-store', 'start', names);
  await vi.advanceTimersByTimeAsync(60_000);
  await run;
  expect(poster.mock.calls.length).toBeGreaterThan(1);
  expect(demoView('no-store').status).toBe('noReadings');
  expect(readDemo('no-store')?.seen).toBe(false);
  expect(times.length).toBeGreaterThan(poster.mock.calls.length);
  expect(times.slice(1).every((time, index) => time - times[index] >= 1_000)).toBe(true);
});

it('honors Retry-After before and after resuming', async () => {
  poster.mockResolvedValueOnce(new Response(null, { status: 429, headers: { 'Retry-After': '75' } }));
  const run = operateDemo('throttled', 'start', names);
  await vi.advanceTimersByTimeAsync(60_000);
  await run;
  expect(poster).toHaveBeenCalledTimes(1);
  expect(demoView('throttled').status).toBe('noReadings');
  const resumed = operateDemo('throttled', 'resume', names);
  await vi.advanceTimersByTimeAsync(14_999);
  expect(poster).toHaveBeenCalledTimes(1);
  await vi.advanceTimersByTimeAsync(1);
  expect(poster).toHaveBeenCalledTimes(2);
  expect(poster.mock.calls[1][1].headers.Authorization).toBe('Bearer rotated-test-bearer');
  expect(calls.filter((name) => name === 'RotateIntegrationToken')).toHaveLength(1);
  window.dispatchEvent(new Event('pagehide'));
  await resumed;
});

it('reports a refused connection without exposing the response or replacing the message with a timeout', async () => {
  poster.mockResolvedValue(new Response('test-bearer must stay in memory', { status: 403 }));
  const run = operateDemo('refused', 'start', names);
  await vi.advanceTimersByTimeAsync(60_000);
  await run;
  expect(demoView('refused').status).toBe('sendFailed');
  expect(readDemo('refused')?.seen).toBe(false);
  expect(poster).toHaveBeenCalledTimes(1);
});

it.each([['PublishDeviceProfile', 'ruleLimit'], ['CreateIntegration', 'integrationLimit']])(
  'reports %s and removes partial setup', async (operation, issue) => {
    fail = operation;
    await operateDemo('partial', 'start', names);
    expect(demoView('partial').status).toBe(issue);
    expect(readDemo('partial')?.attempted.length).toBeGreaterThan(0);
    expect(poster).not.toHaveBeenCalled();
    fail = undefined;
    await operateDemo('partial', 'remove', names);
    expect(demoView('partial').status).toBe('removed');
    expect(objects.size).toBe(0);
  },
);

it('retries partial removal and preserves even an exact-token replacement without the demo marker', async () => {
  const running = operateDemo('remove', 'start', names);
  await vi.advanceTimersByTimeAsync(1);
  invalidateTenantSession();
  await running;
  const journal = readDemo('remove')!;
  const customer = demoToken(journal.id, devices[1]);
  insert('Device', { token: customer, name: 'Customer temperature sensor', description: 'Customer equipment' });
  const prefixOnly = demoToken(journal.id, 'customer');
  insert('Device', { token: prefixOnly, name: 'Other customer sensor', description: demoMarker(journal.id) });
  fail = 'DeleteIntegration';
  await operateDemo('remove', 'remove', names);
  expect(demoView('remove').status).toBe('removeFailed');
  expect(readDemo('remove')?.attempted).toEqual(['integration']);
  fail = undefined;
  await operateDemo('remove', 'remove', names);
  expect(readDemo('remove')).toBeNull();
  expect([...objects.keys()]).toEqual([customer, prefixOnly]);
  expect(calls.indexOf('DeleteDashboard')).toBeLessThan(calls.indexOf('DeleteDevice'));
  expect(calls.indexOf('DeleteDeviceType')).toBeLessThan(calls.indexOf('DeleteDeviceProfile'));
});

it('rechecks the registry before writing anything', async () => {
  registryOccupied = true;
  await operateDemo('occupied', 'start', names);
  expect(demoView('occupied').status).toBe('notEmpty');
  expect(calls).toEqual(['Devices']);
  expect(readDemo('occupied')).toBeNull();
});

it('does not start or rotate while another tab owns the lock', async () => {
  const lock = navigator.locks.request('devicechain-live-demo', {}, () => new Promise<void>((resolve) => {
    setTimeout(resolve, 100);
  }));
  await operateDemo('locked', 'start', names);
  expect(demoView('locked').status).toBe('otherTab');
  expect(calls).toEqual([]);
  await vi.advanceTimersByTimeAsync(100);
  await lock;
});

it('keeps the stuck door hot long enough to raise an alarm and then sends recovery', () => {
  const id = 'a'.repeat(32);
  const predicate = JSON.parse(alarmRule(demoToken(id, 'rule'), names.rule));
  expect(predicate).toMatchObject({ type: 'duration', hold: '75s', actions: [{ type: 'raiseAlarm' }] });
  expect(predicate.when.cel).toContain('m["temperature"] > 8.0');
  for (let elapsed = 65_000; elapsed <= 180_000; elapsed += 5_000) {
    const [stuck, ...others] = readings(id, 0, elapsed);
    expect(stuck.door && stuck.temperature > 8).toBe(true);
    expect(others.every(({ temperature }) => temperature < 8)).toBe(true);
  }
  expect(readings(id, 0, 240_000)[0].door).toBe(false);
  expect(readings(id, 0, 300_000)[0].temperature).toBeLessThan(8);
});

it('does not send after the original 20-minute window, including after a reload', async () => {
  saveDemo('expired', {
    id: 'a'.repeat(32), attempted: ['integration'], startedAt: Date.now() - 20 * 60_000,
    nextSendAt: 0, seen: true, removing: false,
  });
  await operateDemo('expired', 'resume', names);
  expect(demoView('expired').status).toBe('ended');
  expect(calls).toEqual([]);
  expect(poster).not.toHaveBeenCalled();
});

it('ends an active sender after 20 minutes', async () => {
  const running = operateDemo('end', 'start', names);
  await vi.advanceTimersByTimeAsync(1);
  stored = demoToken(readDemo('end')!.id, devices[0]);
  await vi.advanceTimersByTimeAsync(20 * 60_000);
  await running;
  expect(demoView('end').status).toBe('ended');
  expect(poster).toHaveBeenCalledTimes(240);
});
