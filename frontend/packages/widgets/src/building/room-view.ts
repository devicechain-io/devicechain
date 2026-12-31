// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the console's building pages and the building widget decide alike about a building seen through
// buildingView, and about its devices: what rooms are called, which devices are read, and what state one
// is in. Pure functions. Not part of the published package.
import type { BuildingView } from '@devicechain/dashboards';

import type { FloorSelection } from './floor-selection';

interface Words {
  /** A floor has a number only: how many floors there are below it is not told. */
  floor: (number: number) => string;
  /** A room whose area has no name to show. */
  room: (number: number) => string;
}

/** The visible floors as a plan. A room is called by its area; several of one area are numbered. */
export function floorsOf({ floors }: BuildingView, areaNames: ReadonlyMap<string, string>, words: Words) {
  return floors.map(({ number, rooms }) => {
    const name = words.floor(number);
    const areaOf = rooms.map(({ areaToken }) => areaNames.get(areaToken ?? ''));
    return {
      key: String(number), name, short: name, order: number, z: number,
      rooms: rooms.map(({ key, outline }, i) => {
        const area = areaOf[i];
        const alike = areaOf.filter((other) => other === area).length > 1;
        const nth = areaOf.slice(0, i + 1).filter((other) => other === area).length;
        return { key, polygon: outline, name: !area ? words.room(i + 1) : alike ? `${area} (${nth})` : area };
      }),
    };
  });
}

/** Where the visible devices are. A withheld position is no position, whatever else was sent. */
export const placementsOf = (view: BuildingView) => view.floors.flatMap(({ number, rooms }) => rooms.flatMap((room) => room.devices.map(({ token, position }) => ({
  deviceToken: token, floorKey: String(number), roomKey: room.key, point: view.positionWithheld ? null : position,
}))));

/** With more devices in the building, only those of the floor shown are read, or of the chosen room when that floor has more. */
export const MAX_READ = 200;

interface Source {
  deviceToken: string;
  floorKey: string | null;
  roomKey: string | null;
}

/** The devices to read now. There is no read for many at once, so a large building is read in parts. */
export function devicesToRead(sources: readonly Source[], chosen: FloorSelection, several: boolean): { tokens: string[]; crowded: boolean; crowdedFloor: boolean } {
  const many = (of: readonly Source[]) => new Set(of.map((p) => p.deviceToken)).size > MAX_READ;
  const crowded = many(sources);
  const here = sources.filter((p) => p.floorKey === chosen.floor);
  const crowdedFloor = crowded && (!several || many(here));
  // One that needs a place is on no floor. Chosen, it is read all the same.
  const asked = !crowded ? sources : [...(crowdedFloor ? here.filter((p) => p.roomKey === (chosen.room ?? null)) : here), ...sources.filter((p) => p.floorKey === null && p.deviceToken === chosen.device)];
  return { tokens: [...new Set(asked.map((p) => p.deviceToken))].sort(), crowded, crowdedFloor };
}

const URGENCY = ['CRITICAL', 'MAJOR', 'MINOR', 'WARNING', 'INDETERMINATE'];
/** The most urgent is 0. */
export const rank = (severity: string) => (URGENCY.indexOf(severity) + URGENCY.length + 1) % (URGENCY.length + 1);

export type DeviceState = 'alarm' | 'warning' | 'reporting' | 'silent';

/** An alarm decides first. Without a reading nothing is claimed about the device. */
export function deviceState(alarms: readonly { severity: string }[] | undefined, readings: readonly unknown[] | string | undefined): DeviceState {
  if (alarms?.length) return rank(alarms[0].severity) < 2 ? 'alarm' : 'warning';
  return Array.isArray(readings) && readings.length > 0 ? 'reporting' : 'silent';
}

/** By floor: how many devices have an alarm, and what the most urgent of them amounts to. */
export function alarmsByFloor(devices: readonly { floor: string | null; alarms: readonly unknown[]; state: DeviceState }[]) {
  const on = new Map<string, { count: number; state: DeviceState }>();
  for (const { floor: key, alarms: active, state } of devices) {
    if (key === null || active.length === 0) continue;
    const known = on.get(key);
    on.set(key, { count: (known?.count ?? 0) + 1, state: known?.state === 'alarm' ? 'alarm' : state });
  }
  return on;
}

/** The reading shown where there is room for one: what the most urgent alarm is about, else the first by name. */
export function shownReading<R extends { name: string }>({ readings, alarms }: { readings: readonly R[] | string | undefined; alarms: readonly { metricKey?: string | null }[] }): R | undefined {
  if (!Array.isArray(readings)) return undefined;
  return readings.find(({ name }) => name === alarms[0]?.metricKey) ?? readings[0];
}
