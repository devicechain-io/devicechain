// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n, { type TFunction } from 'i18next';
import type { Alarm } from '@/lib/api/alarms';
import type { BuildingPlan } from '@/lib/api/buildings';
import { formatNumber, formatDateTime } from '@/lib/format';
import { recordName } from '@/lib/record-name';
import type { DeviceState, Reading } from './live';

/** A device of the floor with what is known about it now. */
export interface PlanDevice {
  token: string;
  name: string | null;
  /** Null while it needs a place. */
  room: string | null;
  /** Null when the caller may not see it or there is none. Never drawn then. */
  point: BuildingPlan['placements'][number]['point'];
  readings: Reading[] | 'failed' | undefined;
  /** The most urgent first. */
  alarms: Alarm[];
  state: DeviceState;
}

/** One choice, shared by the drawing and the list. */
export interface Selection {
  room?: string;
  device?: string;
}

export function metresText(metres: number): string {
  return new Intl.NumberFormat(i18n.resolvedLanguage ?? 'en', { style: 'unit', unit: 'meter' }).format(metres);
}

/** A place on the plan in words; in picture pixels while there is no scale. */
export function placeText([right, ahead]: readonly [number, number], metric: boolean, t: TFunction<'buildings'>): string {
  return metric ? t('place', { right: formatNumber(right), ahead: formatNumber(ahead) })
    : t('placePixels', { right: formatNumber(Math.round(right)), ahead: formatNumber(Math.round(ahead)) });
}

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
    recordName(device), room, t(`state_${device.state}`),
    reading && `${reading.name} ${readingText(reading)}, ${formatDateTime(reading.occurredTime)}`,
  ].filter(Boolean).join(', ');
}
