// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n, { type TFunction } from 'i18next';
import type { Alarm } from '@/lib/api/alarms';
import type { BuildingPlan } from '@/lib/api/buildings';
import type { LatestMeasurement } from '@/lib/api/device-state';
import { formatNumber, formatDateTime } from '@/lib/format';
import { recordName } from '@/lib/record-name';
import type { DeviceState } from './live';

/** A device of the floor with what is known about it now. */
export interface PlanDevice {
  token: string;
  name: string | null;
  /** Null while it needs a place. */
  room: string | null;
  /** Null when the caller may not see it or there is none. Never drawn then. */
  point: BuildingPlan['placements'][number]['point'];
  readings: LatestMeasurement[] | 'failed' | undefined;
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

export function readingText(reading: LatestMeasurement): string {
  return reading.value !== null ? formatNumber(reading.value) : reading.textValue ?? '—';
}

/** The reading shown where there is room for one: the first by name, so that it stays the same one. */
export function firstReading({ readings }: PlanDevice): LatestMeasurement | undefined {
  return Array.isArray(readings) ? readings[0] : undefined;
}

/** Everything the drawing shows of a device, as one sentence for a screen reader. */
export function spokenDevice(device: PlanDevice, room: string | undefined, t: TFunction<'buildings'>): string {
  const reading = firstReading(device);
  return [
    recordName(device), room, t(`state_${device.state}`),
    reading && `${reading.name} ${readingText(reading)}, ${formatDateTime(reading.occurredTime)}`,
  ].filter(Boolean).join(', ');
}
