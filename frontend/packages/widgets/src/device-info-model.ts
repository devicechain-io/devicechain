// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { DeviceInfo, DevicePresence, MemberPresence } from '@devicechain/dashboards';

import type { InfoSnapshot } from './device-info-feed';
import type { DeviceInfoStrings } from './device-info-strings';
import { lastActivityMs, presenceKind } from './presence-model';
import { formatLastSeen } from './widgets/device-status';

export const INFO_COLUMN_SOURCES = ['presence', 'lastSeen', 'deviceType', 'location', 'area', 'metadata'] as const;
type InfoSource = typeof INFO_COLUMN_SOURCES[number];

export interface InfoColumn {
  id: string;
  source: InfoSource;
  heading: string;
  key: string;
}

export interface InfoCell {
  text: string;
  sort?: string | number;
  time?: number;
  since?: number;
  offline?: boolean;
  numeric?: number;
}

export function infoColumns(raw: unknown, words: DeviceInfoStrings): InfoColumn[] {
  if (!Array.isArray(raw)) return [];
  const columns = new Map<string, InfoColumn>();
  for (const item of raw) {
    if (item === null || typeof item !== 'object') continue;
    const source = INFO_COLUMN_SOURCES.find((candidate) => candidate === item.source);
    if (!source) continue;
    const key = source === 'metadata' && typeof item.key === 'string' ? item.key : '';
    if (source === 'metadata' && !key.trim()) continue;
    const id = source === 'metadata' ? `metadata:${key}` : source;
    const heading = typeof item.label === 'string' && item.label !== '' ? item.label : source === 'metadata' ? key : words[source];
    columns.set(id, { id, source, heading, key });
  }
  return [...columns.values()];
}

export function snapshotText(status: Exclude<InfoSnapshot<unknown>['status'], 'ready'>, words: DeviceInfoStrings): InfoCell {
  return { text: status === 'pending' ? words.loading : words[status] };
}

export function presenceCell(
  state: (MemberPresence & Pick<DevicePresence, 'lastConnectTime' | 'lastDisconnectTime'>) | undefined,
  source: 'presence' | 'lastSeen',
  words: DeviceInfoStrings,
): InfoCell {
  const kind = presenceKind(state);
  if (kind === 'pending' || kind === 'failed') return snapshotText(kind, words);
  if (kind === 'unknown') return { text: source === 'presence' ? words.unknown : words.missing };
  if (state?.status !== 'ready') return { text: words.unknown };
  if (source === 'lastSeen') {
    const seen = lastActivityMs(state);
    return seen === undefined ? { text: words.missing } : { text: formatLastSeen(seen), sort: seen, time: seen };
  }
  const since = Date.parse((state.active ? state.lastConnectTime : state.lastDisconnectTime) ?? '');
  return { text: words[kind], sort: state.active ? 1 : 0, offline: !state.active, since: Number.isFinite(since) ? since : undefined };
}

export function fleetPresenceCell(
  snapshot: InfoSnapshot<DevicePresence>,
  token: string,
  source: 'presence' | 'lastSeen',
  words: DeviceInfoStrings,
): InfoCell {
  if (snapshot.status !== 'ready') return snapshotText(snapshot.status, words);
  const row = snapshot.rows.get(token);
  return presenceCell(row ? { ...row, status: 'ready' } : { status: 'unknown' }, source, words);
}

export function textCell(value: string | null | undefined, words: DeviceInfoStrings): InfoCell {
  return value == null || value === '' ? { text: words.missing } : { text: value, sort: value };
}

export function metadataObject(raw: string | null): Record<string, unknown> | undefined {
  if (!raw) return {};
  try {
    const parsed: unknown = JSON.parse(raw);
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
    return parsed as Record<string, unknown>;
  } catch {
    return undefined;
  }
}

export function metadataCell(metadata: Record<string, unknown> | undefined, key: string, words: DeviceInfoStrings): InfoCell {
  if (!metadata) return { text: words.failed };
  const value = Object.prototype.hasOwnProperty.call(metadata, key) ? metadata[key] : undefined;
  if (value == null) return { text: words.missing };
  if (typeof value === 'number') {
    return Number.isFinite(value) ? { text: String(value), sort: value, numeric: value } : { text: words.failed };
  }
  if (typeof value === 'boolean') return { text: value ? words.yes : words.no, sort: value ? 1 : 0 };
  return textCell(typeof value === 'string' ? value : JSON.stringify(value), words);
}

export function deviceInfoCell(
  row: DeviceInfo,
  source: 'deviceType' | 'location' | 'area' | 'customers',
  words: DeviceInfoStrings,
): InfoCell {
  switch (source) {
    case 'deviceType':
      return textCell(row.deviceType.name || row.deviceType.token, words);
    case 'location': {
      if (row.positionWithheld) return { text: words.forbidden };
      const p = row.installedPosition;
      return textCell(p && Number.isFinite(p.latitude) && Number.isFinite(p.longitude)
        ? `${p.latitude.toFixed(5)}, ${p.longitude.toFixed(5)}`
        : null, words);
    }
    case 'area':
    case 'customers': {
      const prefix = source === 'area' ? 'area:' : 'customer:';
      if (!row.anchors) return { text: words.unsupported };
      if (row.anchors.status !== 'ready') return snapshotText(row.anchors.status, words);
      return textCell(
        [...new Set(row.anchors.values.filter((value) => value.startsWith(prefix)).map((value) => value.slice(prefix.length)))].sort().join(', '),
        words,
      );
    }
  }
}
