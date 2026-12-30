// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the devices on a plan report now: their readings and their active alarms.
import { useEffect, useMemo, useState } from 'react';
import type { BuildingPlan, Session } from '@/lib/api/buildings';
import { listAlarms, type Alarm } from '@/lib/api/alarms';
import { getDeviceMetricVocabulary, getDeviceNames } from '@/lib/api/device-management';
import { getLatestMeasurements, type LatestMeasurement } from '@/lib/api/device-state';
import { useQuery } from '@/lib/hooks/use-query';

const REFRESH_MS = 60_000;
/** There is no read for many devices at once, so a few are asked at a time. */
const AT_ONCE = 6;
/** With more devices in the building, only those of the floor shown are read, or of the chosen room when that floor has more. */
export const MAX_READ = 200;

/** A reading with the unit the device's profile gives it. Without one the value stands bare. */
export type Reading = LatestMeasurement & { unit?: string };
export type Readings = ReadonlyMap<string, Reading[] | 'failed'>;

async function unitsOf(device: string): Promise<ReadonlyMap<string, string>> {
  const metrics = await getDeviceMetricVocabulary(device);
  return new Map((metrics ?? []).flatMap(({ metricKey, unit }) => (unit ? [[metricKey, unit] as const] : [])));
}

/**
 * The last readings of the devices, read again every minute while the page is in view. A device that is no
 * longer asked for has none: its last one would stay as it was and look current.
 */
export function useReadings(devices: readonly string[], allowed: boolean, session: Session, units = true): Readings {
  const [readings, setReadings] = useState<Readings>(new Map());
  const key = devices.join('\n');
  const [askedKey, setAskedKey] = useState(key);
  if (askedKey !== key) {
    setAskedKey(key);
    const asked = new Set(devices);
    setReadings(new Map([...readings].filter(([device]) => asked.has(device))));
  }
  useEffect(() => {
    if (!allowed || !key) return;
    let stopped = false;
    let timer: number | undefined;
    const live = () => !stopped && session.ownsSession();
    const round = async () => {
      const waiting = document.hidden ? [] : key.split('\n');
      await Promise.all(Array.from({ length: AT_ONCE }, async () => {
        for (let token = waiting.shift(); token && live(); token = waiting.shift()) {
          const device = token;
          // The unit is asked for each time: a new version of the profile may change it.
          const [answer, unit] = await Promise.all([
            getLatestMeasurements(device).then(({ readings: all }) => all, () => 'failed' as const),
            units ? unitsOf(device).catch(() => undefined) : undefined,
          ]);
          if (live()) setReadings((old) => new Map(old).set(device, answer === 'failed' ? answer : answer.map((r) => ({ ...r, unit: unit?.get(r.name) }))));
        }
      }));
      if (live()) timer = window.setTimeout(() => void round(), REFRESH_MS);
    };
    void round();
    return () => { stopped = true; window.clearTimeout(timer); };
  }, [key, allowed, session, units]);
  return readings;
}

/** A lookup by ID takes at most 1,000. What one of them does not answer is left out. */
export async function inBatches<T>(tokens: string[], read: (batch: string[]) => Promise<T[]>): Promise<T[]> {
  const batches = Array.from({ length: Math.ceil(tokens.length / 1000) }, (_, i) => tokens.slice(i * 1000, (i + 1) * 1000));
  return (await Promise.all(batches.map((batch) => read(batch).catch(() => [])))).flat();
}

/**
 * What the devices of the plan are called. The plan names only those in a room, so the others are asked
 * for, and `chosen` with them: a device about to be placed. Without an answer they keep their ID.
 */
export function useDeviceNames({ floors, placements }: { floors: BuildingPlan['floors']; placements: readonly { deviceToken: string }[] }, chosen?: string): ReadonlyMap<string, string | null> {
  const known = useMemo(() => new Map(floors.flatMap(({ rooms }) => rooms).flatMap((room) => room.devices.map((d) => [d.token, d.name ?? null] as const))), [floors]);
  const wanted = [...new Set([...placements.map((p) => p.deviceToken), ...(chosen ? [chosen] : [])])].filter((token) => !known.has(token)).sort();
  const key = wanted.join('\n');
  const { data } = useQuery(() => inBatches(key ? key.split('\n') : [], getDeviceNames), [key]);
  return useMemo(() => new Map([...(data ?? []).map((d) => [d.token, d.name ?? null] as const), ...known]), [data, known]);
}

const ALARM_PAGE = 1000;
const ALARM_PAGES = 5;
const URGENCY = ['CRITICAL', 'MAJOR', 'MINOR', 'WARNING', 'INDETERMINATE'];
/** The most urgent is 0. */
export const rank = (severity: string) => (URGENCY.indexOf(severity) + URGENCY.length + 1) % (URGENCY.length + 1);

export interface ActiveAlarms {
  /** By device, the most urgent first. */
  of: ReadonlyMap<string, Alarm[]>;
  /** False when there are more active alarms than were read: a device without one here may still have one. */
  complete: boolean;
}

async function activeAlarms(session: Session): Promise<ActiveAlarms> {
  const of = new Map<string, Alarm[]>();
  let complete = false;
  for (let pageNumber = 1; pageNumber <= ALARM_PAGES && !complete; pageNumber++) {
    const { results } = await listAlarms({ pageNumber, pageSize: ALARM_PAGE, state: 'ACTIVE' });
    if (!session.ownsSession()) break;
    for (const alarm of results) {
      const device = alarm.originatorType === 'device' && alarm.originatorToken;
      if (device) of.set(device, [...(of.get(device) ?? []), alarm]);
    }
    complete = results.length < ALARM_PAGE;
  }
  for (const alarms of of.values()) alarms.sort((a, b) => rank(a.severity) - rank(b.severity));
  return { of, complete };
}

export function useActiveAlarms(allowed: boolean, session: Session) {
  const query = useQuery(() => (allowed ? activeAlarms(session) : Promise.resolve(null)), [allowed, session]);
  useRefresh(query.refetch);
  return query;
}

/** Reads again every minute while the page is in view. */
export function useRefresh(refetch: () => void) {
  useEffect(() => {
    const timer = window.setInterval(() => { if (!document.hidden) refetch(); }, REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [refetch]);
}

export type DeviceState = 'alarm' | 'warning' | 'reporting' | 'silent';

/** An alarm decides first. Without a reading nothing is claimed about the device. */
export function deviceState(alarms: readonly Alarm[] | undefined, readings: LatestMeasurement[] | 'failed' | undefined): DeviceState {
  if (alarms?.length) return rank(alarms[0].severity) < 2 ? 'alarm' : 'warning';
  return Array.isArray(readings) && readings.length > 0 ? 'reporting' : 'silent';
}
