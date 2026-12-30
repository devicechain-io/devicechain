// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The devices of a building with what they report now, for the drawing and the list of every building page.
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { Notice } from '@/components/ui/notice';
import type { BuildingPlan, Session } from '@/lib/api/buildings';
import '@/i18n/lazy/buildings';
import type { FloorSelection } from './floor-selection';
import { MAX_READ, deviceState, useActiveAlarms, useReadings, type DeviceState } from './live';
import type { PlanDevice } from './plan-device';

interface Asked {
  placements: BuildingPlan['placements'];
  /** Every device to read and where it counts: those placed, and those linked to equipment. */
  sources?: readonly Pick<BuildingPlan['placements'][number], 'deviceToken' | 'floorKey' | 'roomKey'>[];
  names: ReadonlyMap<string, string | null>;
  chosen: FloorSelection;
  /** There is more than one floor. */
  several: boolean;
  session: Session;
  /** Whether to ask for the units of the readings, which needs the right to read every device. */
  units?: boolean;
}

export function usePlanDevices({ placements, sources = placements, names, chosen, several, session, units = true }: Asked) {
  const { claims } = useAuth();
  const mayReadState = hasAuthority(claims, 'state:read');
  const mayReadAlarms = hasAuthority(claims, 'alarm:read');
  const many = (of: readonly { deviceToken: string }[]) => new Set(of.map((p) => p.deviceToken)).size > MAX_READ;
  const crowded = many(sources);
  const here = sources.filter((p) => p.floorKey === chosen.floor);
  const crowdedFloor = crowded && (!several || many(here));
  // One that needs a place is on no floor. Chosen, it is read all the same.
  const asked = !crowded ? sources : [...(crowdedFloor ? here.filter((p) => p.roomKey === (chosen.room ?? null)) : here), ...sources.filter((p) => p.floorKey === null && p.deviceToken === chosen.device)];
  const askedTokens = [...new Set(asked.map((p) => p.deviceToken))].sort();
  const readings = useReadings(askedTokens, mayReadState, session, units);
  const alarms = useActiveAlarms(mayReadAlarms, session);

  const askedKey = askedTokens.join('\n');
  const devices = useMemo<PlanDevice[]>(() => {
    const reads = new Set(askedKey.split('\n'));
    return placements.map(({ deviceToken: token, floorKey, roomKey, point }) => ({
      token, name: names.get(token) ?? null, floor: floorKey, room: roomKey, point,
      readings: readings.get(token), unread: !reads.has(token), alarms: alarms.data?.of.get(token) ?? [],
      state: deviceState(alarms.data?.of.get(token), readings.get(token)),
    }));
  }, [placements, askedKey, names, readings, alarms.data]);
  const alarmsOn = useMemo(() => {
    const on = new Map<string, { count: number; state: DeviceState }>();
    for (const { floor: key, alarms: active, state } of devices) {
      if (key === null || active.length === 0) continue;
      const known = on.get(key);
      on.set(key, { count: (known?.count ?? 0) + 1, state: known?.state === 'alarm' ? 'alarm' : state });
    }
    return on;
  }, [devices]);
  return { devices, alarmsOn, readings, alarms, mayReadState, mayReadAlarms, crowded, crowdedFloor };
}

/** What is missing from the readings and alarms shown, and why. */
export function LiveNotices({ live: { alarms, mayReadState, mayReadAlarms, crowded, crowdedFloor } }: { live: ReturnType<typeof usePlanDevices> }) {
  const { t } = useTranslation('buildings');
  return (
    <>
      {!mayReadState && <Notice>{t('noReadingRight')}</Notice>}
      {!mayReadAlarms ? <Notice>{t('noAlarmRight')}</Notice>
        : alarms.error ? <Notice role="status">{t('alarmsFailed')}</Notice>
          : alarms.data?.complete === false && <Notice role="status">{t('alarmsPartial')}</Notice>}
      {crowded && mayReadState && <Notice>{t(crowdedFloor ? 'crowded' : 'crowdedBuilding', { count: MAX_READ })}</Notice>}
    </>
  );
}
