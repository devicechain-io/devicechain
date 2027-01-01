// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// How an alarm names the thing it was raised on and prints its value, shared by the tenant
// alarm list and the alarms tab on a device.
import { useTranslation } from 'react-i18next';
import { useTenantSession } from '@/auth/useTenantSession';
import { useBuildingsHere } from '@/lib/buildings-here';
import { ROOM_TOKEN, roomPath } from '@/lib/room-link';
import { useQuery } from '@/lib/hooks/use-query';
import type { RoomOwner } from '@/lib/api/room-fences';
import '@/i18n/lazy/buildings';
import { Link } from 'react-router-dom';
import { formatValue } from '@devicechain/widget-sdk';
import { formatUnit } from '@devicechain/dashboards';

interface Originator {
  originatorType: string;
  originatorId: string;
  originatorToken?: string | null;
}

/** The originator's token, or "type #id" when it cannot be resolved (deleted, or not a device). */
export function originatorLabel(a: Originator): string {
  if (a.originatorToken) return a.originatorToken;
  return `${a.originatorType} #${a.originatorId}`;
}

/** The originator's name when it has one, else its token (see originatorLabel). */
export function originatorDisplayName(a: Originator & { originatorName?: string | null }): string {
  return a.originatorName?.trim() || originatorLabel(a);
}

/** The alarm's authored name when it has one, else its key. */
export function alarmDisplayName(a: { alarmKey: string; alarmName?: string | null }): string {
  return a.alarmName?.trim() || a.alarmKey;
}

/** One lookup per page. Even a hand-made geofence can have a room-shaped ID.
 * The answer stays while the same page is read again, never for another reader or after a refusal. */
export function useAlarmRooms(rows: readonly { alarmKey: string }[], revision?: unknown) {
  const enabled = useBuildingsHere() === 'on';
  const session = useTenantSession();
  const tokens = [...new Set(rows.map((row) => row.alarmKey).filter((key) => ROOM_TOKEN.test(key)))];
  const key = JSON.stringify(tokens);
  const owners = useQuery(async () => {
    if (!enabled || !tokens.length) return null;
    const { roomOwnersOf } = await import('@/lib/api/room-fences');
    return roomOwnersOf(tokens);
  }, [enabled, session, key, revision], [enabled, session, key]);
  const rooms = owners.error ? null : owners.data;
  return (alarmKey: string) => rooms?.get(alarmKey);
}

export function AlarmRoom({ owner }: { owner?: RoomOwner }) {
  const { t } = useTranslation('buildings');
  if (!owner) return null;
  return (
    <Link to={roomPath(owner)} className="text-primary underline underline-offset-2">
      {t('alarmRoom', { building: owner.buildingName, floor: owner.floorName, room: owner.roomName })}
    </Link>
  );
}

/** The path of the device an alarm was raised on, or null when the originator is not a device. */
export function originatorDevicePath(a: Originator): string | null {
  if (a.originatorType.toLowerCase() !== 'device' || !a.originatorToken) return null;
  return `/devices/${encodeURIComponent(a.originatorToken)}`;
}

/** The originator as a link to its device page when it is a device, plain text otherwise. */
export function OriginatorLink({ alarm }: { alarm: Originator & { originatorName?: string | null } }) {
  const path = originatorDevicePath(alarm);
  const label = originatorDisplayName(alarm);
  if (!path) return <>{label}</>;
  return (
    <Link to={path} className="text-primary underline-offset-2 hover:underline" data-shot="alarm-device-link">
      {label}
    </Link>
  );
}

/**
 * An alarm's value as the dashboard prints a metric, followed by the unit its profile declares
 * for the metric when one is known. No value is a dash, with no unit after it.
 */
export function formatAlarmValue(value: number | null | undefined, unit?: string | null): string {
  const text = formatValue(value);
  return value == null || !unit ? text : `${text} ${formatUnit(unit)}`;
}
