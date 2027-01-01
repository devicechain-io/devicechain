// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Devices by the position they report. Only what the server placed in a room of the plan shown gets a
// place here, and only for as long as that position is fresh is it said to be where the device is.
import { useEffect, useMemo, useState } from 'react';
import { hasAuthority } from '@devicechain/client';
import { formatAge } from '@devicechain/widget-sdk';
import { useAuth } from '@/auth/AuthProvider';
import type { BuildingRoom, Session } from '@/lib/api/buildings';
import { readReportedPositions, type ReportedPosition } from '@/lib/api/reported-positions';
import { useQuery } from '@/lib/hooks/use-query';
import { useRefresh } from './live';

/** The server's own limit. It tells only how old a position was when it was asked. */
const FRESH_MS = 5 * 60_000;

/** A device the server placed in a room. */
export interface SeenDevice {
  token: string;
  name: string | null;
  /** What it is called on the plan and in the list beside it. */
  number: number;
  floor: string;
  room: string;
  /** In metres of the plan. */
  point: { x: number; y: number };
  /** Horizontal error radius in metres, including for an old position in the list. */
  accuracy: number | null;
  fixTime: string;
  age: string;
  /** It has become too old since it was read. */
  old: boolean;
}
export interface UnplacedDevice {
  token: string;
  name: string | null;
  status: Exclude<ReportedPosition['status'], 'PLACED'>;
  fixTime: string | null;
  age: string | null;
}

interface Asked {
  building: string;
  /** The plan that is shown. Another one may have the same room elsewhere. */
  version: string;
  floors: readonly { key: string; rooms: readonly Pick<BuildingRoom, 'key' | 'polygon'>[] }[];
  /** The devices of the plan. */
  first: readonly { deviceToken: string }[];
  names: ReadonlyMap<string, string | null>;
  session: Session;
  /** Whether the last answer stays when the next one fails. Not for a member whose access may be what changed. */
  keep: boolean;
}

/** Null: nothing of this is shown. */
export function useReported({ building, version, floors, first, names, session, keep }: Asked) {
  const { claims } = useAuth();
  const allowed = hasAuthority(claims, 'location:read');
  const key = [...new Set(first.map((p) => p.deviceToken))].sort().join('\n');
  const query = useQuery(async () => {
    if (!allowed) return null;
    const read = readReportedPositions(building, key ? key.split('\n') : [], session);
    return keep ? read : read.catch(() => 'failed' as const);
  }, [building, version, key, session, allowed, keep]);
  useRefresh(query.refetch);
  const { data, loading } = query;

  // The ages grow also when a read fails, and a position gets too old between two reads.
  const [at, tick] = useState(() => ({ now: Date.now(), loading }));
  if (at.loading !== loading) tick({ now: Date.now(), loading });
  const { now } = at;
  const answer = data === 'failed' ? null : data;
  const { seen, unplaced } = useMemo(() => {
    const rooms = new Map(floors.flatMap((floor) => floor.rooms.map((room) => [room.key, { floor: floor.key, x: Math.min(...room.polygon.map(({ x }) => x)), y: Math.min(...room.polygon.map(({ y }) => y)) }] as const)));
    const seen: SeenDevice[] = [];
    const unplaced: UnplacedDevice[] = [];
    const called = (answer?.devices ?? []).map((device) => ({ ...device, name: device.name ?? names.get(device.token) ?? null }));
    for (const { token, name, version: of, status, room, position, accuracy, fixTime } of called.sort((a, b) => (a.name ?? a.token).localeCompare(b.name ?? b.token))) {
      const place = rooms.get(room ?? '');
      const elapsed = fixTime ? now - Date.parse(fixTime) : NaN;
      const age = Number.isFinite(elapsed) ? formatAge(Math.max(0, Math.floor(elapsed / 1000))) : null;
      // A time in the future has no age.
      if (status !== 'PLACED') unplaced.push({ token, name, status, fixTime, age: status === 'INVALID_FIX' ? null : age });
      // The answer may be about a plan that is newer than the one shown, or older: the last one stays while the next is read.
      else if (of !== version || !place || !room || !position || !fixTime || !age) unplaced.push({ token, name, status: 'UNKNOWN', fixTime, age });
      else seen.push({ token, name, number: seen.length + 1, floor: place.floor, room, point: { x: place.x + position.x, y: place.y + position.y }, accuracy, fixTime, age, old: elapsed > FRESH_MS });
    }
    return { seen, unplaced };
  }, [answer, floors, names, now, version]);
  useEffect(() => {
    const next = Math.min(...seen.filter(({ old }) => !old).map(({ fixTime }) => Date.parse(fixTime) + FRESH_MS));
    if (next === Infinity) return;
    const timer = window.setTimeout(() => tick((was) => ({ ...was, now: Date.now() })), Math.max(0, next - Date.now()) + 1);
    return () => window.clearTimeout(timer);
  }, [seen]);

  const failed = data === 'failed' || query.error !== null;
  return !answer && !failed ? null : { seen, unplaced, failed, kept: !!answer, asked: answer?.asked ?? 0, total: answer?.total ?? 0 };
}
export type Reported = NonNullable<ReturnType<typeof useReported>>;
