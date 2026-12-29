// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n, { type TFunction } from 'i18next';
import type { Alarm } from '@/lib/api/alarms';
import type { BuildingPlan } from '@/lib/api/buildings';
import { formatNumber, formatDateTime } from '@/lib/format';
import { recordName } from '@/lib/record-name';
import type { DeviceState, Reading } from './live';

/** A device of the building with what is known about it now. */
export interface PlanDevice {
  token: string;
  name: string | null;
  /** Both are null while it needs a place. */
  floor: string | null;
  room: string | null;
  /** Null when the caller may not see it or there is none. Never drawn then. */
  point: BuildingPlan['placements'][number]['point'];
  readings: Reading[] | 'failed' | undefined;
  /** There are too many devices to read them all, and this one is not asked for now. */
  unread: boolean;
  /** The most urgent first. */
  alarms: Alarm[];
  state: DeviceState;
}

export function metresText(metres: number): string {
  return new Intl.NumberFormat(i18n.resolvedLanguage ?? 'en', { style: 'unit', unit: 'meter' }).format(metres);
}

/** A place on the plan in words; in picture pixels while there is no scale. */
export function placeText([right, ahead]: readonly [number, number], metric: boolean, t: TFunction<'buildings'>): string {
  return metric ? t('place', { right: formatNumber(right), ahead: formatNumber(ahead) })
    : t('placePixels', { right: formatNumber(Math.round(right)), ahead: formatNumber(Math.round(ahead)) });
}

/** The state in words. Nothing is said about readings that were not asked for. */
export const stateText = ({ state, readings, unread }: PlanDevice, t: TFunction<'buildings'>) => t(state === 'silent' && unread && !readings ? 'notRead' : `state_${state}`);

/** The value with its unit. */
export function readingText({ value, textValue, unit }: Reading): string {
  const text = value !== null ? formatNumber(value) : textValue ?? '—';
  return unit ? `${text} ${unit}` : text;
}

/** The reading shown where there is room for one: what the most urgent alarm is about, else the first by name. */
export function shownReading({ readings, alarms }: PlanDevice): Reading | undefined {
  if (!Array.isArray(readings)) return undefined;
  return readings.find(({ name }) => name === alarms[0]?.metricKey) ?? readings[0];
}

/** Everything the drawing shows of a device, as one sentence for a screen reader. */
export function spokenDevice(device: PlanDevice, room: string | undefined, t: TFunction<'buildings'>): string {
  const reading = shownReading(device);
  return [
    recordName(device), room, stateText(device, t),
    reading && `${reading.name} ${readingText(reading)}, ${formatDateTime(reading.occurredTime)}`,
  ].filter(Boolean).join(', ');
}
