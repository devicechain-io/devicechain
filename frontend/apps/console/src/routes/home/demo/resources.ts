// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { parseDashboardDefinition, serializeDefinition } from '@devicechain/dashboards';
import { hostWidgetCatalog } from '@devicechain/host-widgets';
import type { RequestOptions } from '@devicechain/client';
import { serverErrorCode } from '@/i18n/signInError';
import {
  createDashboard, deleteDashboard, getDashboard, publishDashboard,
} from '@/lib/api/dashboards';
import {
  createDetectionRule, createDeviceProfile, createDeviceType, createMetricDefinition,
  deleteDetectionRule, deleteDevice, deleteDeviceProfile, deleteDeviceType, deleteMetricDefinition,
  getDevice, getDeviceProfile, getDeviceType, importDevices, listCommandDefinitions,
  listDetectionRules, listDevices, listMetricDefinitions, publishDeviceProfile,
} from '@/lib/api/device-management';
import { createIntegration, deleteIntegration, getIntegration, rotateIntegrationToken } from '@/lib/api/integrations';
import { ALIAS_SCHEME, alarmRule, demoBoard, demoMarker, demoToken, devices, metrics, removalOrder, type DemoNames } from './scenario';

export interface DemoRecord {
  id: string;
  attempted: string[];
  startedAt: number | null;
  seen: boolean;
  nextSendAt: number;
  removing: boolean;
}

export type SetupStep = 'profile' | 'devices' | 'integration' | 'dashboard';
export type DemoIssue = 'notEmpty' | 'integrationLimit' | 'ruleLimit' | 'setupFailed' | 'resumeFailed' |
  'removeFailed' | 'otherTab' | 'unsupported' | 'storageUnavailable' | 'sendFailed';

export class DemoError extends Error {
  constructor(readonly issue: DemoIssue) { super(issue); }
}

export const demoStorageKey = (tenant: string) => 'dc.live-demo.v1.' + tenant;

export function readDemo(tenant: string): DemoRecord | null {
  const raw = localStorage.getItem(demoStorageKey(tenant));
  if (raw === null) return null;
  const data = JSON.parse(raw) as DemoRecord | null;
  if (!data || !/^[a-f0-9]{32}$/.test(data.id) ||
      !Array.isArray(data.attempted) || !data.attempted.every((item) => removalOrder.includes(item)) ||
      !(data.startedAt === null || Number.isFinite(data.startedAt)) || !Number.isFinite(data.nextSendAt) ||
      typeof data.seen !== 'boolean' || typeof data.removing !== 'boolean') {
    throw new DemoError('storageUnavailable');
  }
  return data;
}

export function saveDemo(tenant: string, record: DemoRecord | null) {
  try {
    if (record) localStorage.setItem(demoStorageKey(tenant), JSON.stringify({
      id: record.id, attempted: record.attempted, startedAt: record.startedAt,
      seen: record.seen, nextSendAt: record.nextSendAt, removing: record.removing,
    }));
    else localStorage.removeItem(demoStorageKey(tenant));
  } catch {
    throw new DemoError('storageUnavailable');
  }
}

export async function provisionDemo(
  record: DemoRecord, names: DemoNames, signal: AbortSignal,
  save: () => void, progress: (step: SetupStep) => void,
): Promise<string> {
  const token = (item: string) => demoToken(record.id, item);
  const description = demoMarker(record.id);
  const profileToken = token('profile');
  const deviceTypeToken = token('type');
  // A write already on the wire can settle under the lock. A deferred send or
  // authorization replay must never read credentials from a replacement session.
  const session = { ownsSession: () => !signal.aborted };
  const remember = (...items: string[]) => {
    signal.throwIfAborted();
    // Write ahead so a lost mutation response can still be cleaned up by exact token and marker.
    record.attempted.push(...items);
    save();
  };

  signal.throwIfAborted();
  if ((await listDevices({ pageNumber: 1, pageSize: 1 })).results.length) throw new DemoError('notEmpty');
  progress('profile');
  remember('profile');
  await createDeviceProfile({ token: profileToken, name: names.profile, description }, session);
  for (const metric of metrics) {
    remember(metric);
    await createMetricDefinition({
      token: token(metric), name: names[metric], description, deviceProfileToken: profileToken,
      metricKey: metric, dataType: metric === 'door' ? 'BOOLEAN' : 'DOUBLE',
      ...(metric === 'temperature' && { unit: '°C' }),
    }, session);
  }
  remember('rule');
  try {
    await createDetectionRule({
      token: token('rule'), name: names.rule, description, deviceProfileToken: profileToken,
      enabled: true, definition: alarmRule(token('rule'), names.rule),
    }, session);
    signal.throwIfAborted();
    await publishDeviceProfile(profileToken, undefined, undefined, undefined, session);
  } catch (error) {
    if (serverErrorCode(error) === 'LIMIT_EXCEEDED') throw new DemoError('ruleLimit');
    throw error;
  }

  remember('type');
  await createDeviceType({ token: deviceTypeToken, name: names.type, description, profileToken }, session);
  progress('integration');
  remember('integration');
  let bearer: string;
  try {
    ({ issuedToken: bearer } = await createIntegration({
      token: token('integration'), name: names.integration, description,
      type: 'GENERIC_JSON', enabled: true, deviceTypeTokens: [deviceTypeToken],
      identity: 'ALIAS:' + ALIAS_SCHEME,
      generic: JSON.stringify({ idFrom: 'pointer:/id', timePointer: '/ts' }),
    }, session));
  } catch (error) {
    if (serverErrorCode(error) === 'LIMIT_EXCEEDED') throw new DemoError('integrationLimit');
    throw error;
  }

  progress('devices');
  signal.throwIfAborted();
  if ((await listDevices({ pageNumber: 1, pageSize: 1 })).results.length) throw new DemoError('notEmpty');
  remember(...devices);
  const result = await importDevices(devices.map((device, i) => ({
    token: token(device), name: names.sensor(i + 1), description, deviceTypeToken,
    aliases: [{ scheme: ALIAS_SCHEME, value: token(device) }],
  })), 'NONE', false, session);
  if (result.length !== devices.length || result.some(({ outcome }) => outcome !== 'CREATED')) {
    throw new DemoError('setupFailed');
  }

  progress('dashboard');
  const definition = demoBoard(record.id, names);
  remember('dashboard');
  await createDashboard({
    token: token('dashboard'), name: names.dashboard, description, definition: serializeDefinition(definition),
  }, session);
  signal.throwIfAborted();
  const dashboard = await getDashboard(token('dashboard'));
  if (!dashboard || !belongsToDemo(dashboard, token('dashboard'), record.id)) {
    throw new DemoError('setupFailed');
  }
  signal.throwIfAborted();
  await publishDashboard(token('dashboard'), {
    definition: parseDashboardDefinition(JSON.parse(dashboard.definition), { catalog: hostWidgetCatalog() }),
    expectedUpdatedAt: dashboard.updatedAt,
  }, session);
  signal.throwIfAborted();
  return bearer;
}

type ObjectIdentity = { token: string; description?: string | null };
type DemoLookup = (token: string) => Promise<ObjectIdentity | null | undefined>;
type DemoDelete = (token: string, options: RequestOptions) => Promise<boolean>;

function belongsToDemo(object: ObjectIdentity | null | undefined, token: string, id: string): boolean {
  return object?.token === token && object.description === demoMarker(id);
}

export async function renewDemo(record: DemoRecord, signal: AbortSignal): Promise<string> {
  const token = demoToken(record.id, 'integration');
  signal.throwIfAborted();
  const integration = await getIntegration(token);
  if (!integration || !belongsToDemo(integration, token, record.id) || !integration.enabled ||
      integration.deviceTypes.length !== 1 || integration.deviceTypes[0].token !== demoToken(record.id, 'type')) {
    throw new DemoError('resumeFailed');
  }
  signal.throwIfAborted();
  return (await rotateIntegrationToken(token, { ownsSession: () => !signal.aborted })).issuedToken;
}

export async function removeDemo(record: DemoRecord, signal: AbortSignal, save: () => void): Promise<number> {
  const profileToken = demoToken(record.id, 'profile');
  const session = { ownsSession: () => !signal.aborted };
  const findRule: DemoLookup = async (token) => (await listDetectionRules(profileToken)).find((rule) => rule.token === token);
  const findMetric: DemoLookup = async (token) => (await listMetricDefinitions(profileToken)).find((metric) => metric.token === token);
  const removeProfile: DemoDelete = async (token) => {
    // Profile deletion cascades. Preserve the profile if someone has added their own definitions
    // (or a preceding deletion failed). The type deletion API likewise refuses live references.
    const rules = await listDetectionRules(token);
    signal.throwIfAborted();
    const metrics = await listMetricDefinitions(token);
    signal.throwIfAborted();
    const commands = await listCommandDefinitions(token);
    signal.throwIfAborted();
    if (rules.length || metrics.length || commands.length) throw new DemoError('removeFailed');
    return deleteDeviceProfile(token, session);
  };
  const operations: Record<string, [DemoLookup, DemoDelete]> = {
    dashboard: [getDashboard, deleteDashboard], integration: [getIntegration, deleteIntegration],
    type: [getDeviceType, deleteDeviceType], profile: [getDeviceProfile, removeProfile],
    rule: [findRule, deleteDetectionRule],
    temperature: [findMetric, deleteMetricDefinition], door: [findMetric, deleteMetricDefinition],
  };
  let kept = 0;
  record.removing = true;
  save();
  for (const item of removalOrder) {
    if (!record.attempted.includes(item)) continue;
    signal.throwIfAborted();
    const token = demoToken(record.id, item);
    const [find, remove] = operations[item] ?? [getDevice, deleteDevice];
    try {
      const object = await find(token);
      signal.throwIfAborted();
      if (belongsToDemo(object, token, record.id)) await remove(token, session);
      else if (object) kept++;
    } catch {
      // A failure leaves this exact item in the journal for a later attempt.
      continue;
    }
    record.attempted = record.attempted.filter((pending) => pending !== item);
    save();
  }
  return kept;
}
