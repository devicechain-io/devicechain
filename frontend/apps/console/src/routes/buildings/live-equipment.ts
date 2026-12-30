// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the equipment of a published plan does now. The rules that turn a number into a state are those of
// the dashboard symbols. What they cannot know is said here: how old a reading may be, and why there is none.
import { useEffect, useMemo, useState } from 'react';
import type { TFunction } from 'i18next';
import { readScadaSymbol, type ScadaState, type Threshold } from '@devicechain/widgets/scada';
import type { Alarm } from '@/lib/api/alarms';
import { formatDateTime } from '@/lib/format';
import type { Equipment } from './equipment';
import type { Reading, Readings } from './live';
import { readingText } from './plan-device';

export interface Binding {
  /** Null or absent: no device is linked, or the one that was is gone. */
  device?: { token: string } | null;
  metricKey: string;
  onAt?: number;
  thresholds: Threshold[];
  staleAfterSeconds: number;
  /** The scale of a tank. */
  min?: number;
  max?: number;
}

/** A piece of equipment as the live plan has it. `base` is null for someone who may not see where things stand. */
export type PublishedEquipment = Omit<Equipment, 'base' | 'binding'> & { base: Equipment['base'] | null; binding: Binding };

/** Why its state is not known, or a tank's level. */
export type Gap = 'noDevice' | 'withheld' | 'notRead' | 'failed' | 'noNumber' | 'future' | 'stale' | 'noScale';

export interface LiveEquipment extends PublishedEquipment {
  state: ScadaState;
  gap: Gap | null;
  /** Its last reading, also when that is too old to say anything about now. */
  reading?: Reading;
  /** How full a tank is, 0 to 1. */
  fill?: number;
  alarms: readonly Alarm[];
}

/** The clocks of a device and of this browser may differ by so much. */
const CLOCKS_MS = 60_000;

/** Up to when a reading speaks for now. */
const expires = ({ staleAfterSeconds }: Binding, { occurredTime }: Reading) => Date.parse(occurredTime) + staleAfterSeconds * 1000;

export function readEquipment(body: PublishedEquipment, { readings, allowed, now, alarms = [] }: { readings: Reading[] | 'failed' | undefined; allowed: boolean; now: number; alarms?: readonly Alarm[] }): LiveEquipment {
  const { kind, binding } = body;
  const unknown = (gap: Gap, reading?: Reading): LiveEquipment => ({ ...body, state: readScadaSymbol(kind, undefined).state, gap, reading, alarms });
  if (!binding.device) return unknown('noDevice');
  if (!allowed) return unknown('withheld');
  if (!readings) return unknown('notRead');
  if (readings === 'failed') return unknown('failed');
  // Exactly the metric it was linked to: another one of the device says nothing about it.
  const reading = readings.find(({ name }) => name === binding.metricKey);
  if (!reading || reading.value === null) return unknown('noNumber', reading);
  if (Date.parse(reading.occurredTime) > now + CLOCKS_MS) return unknown('future', reading);
  if (!(now < expires(binding, reading))) return unknown('stale', reading);
  const { state } = readScadaSymbol(kind, reading.value, { onAt: binding.onAt, thresholds: binding.thresholds });
  const { min, max } = binding;
  if (kind !== 'tank') return { ...body, state, gap: null, reading, alarms };
  if (min === undefined || max === undefined || !(min < max)) return { ...body, state, gap: 'noScale', reading, alarms };
  return { ...body, state, gap: null, reading, alarms, fill: Math.min(1, Math.max(0, (reading.value - min) / (max - min))) };
}

/** Reads all of it, and again at the moment the next reading becomes too old: the server is asked only once a minute. */
export function useLiveEquipment(equipment: readonly PublishedEquipment[], readings: Readings, allowed: boolean, alarms: ReadonlyMap<string, Alarm[]> | undefined): LiveEquipment[] {
  const [now, tick] = useState(() => Date.now());
  const [seen, see] = useState(readings);
  if (seen !== readings) { see(readings); tick(Date.now()); }
  const live = useMemo(() => equipment.map((body) => {
    const token = body.binding.device?.token ?? '';
    return readEquipment(body, { readings: readings.get(token), allowed, now, alarms: alarms?.get(token) });
  }), [equipment, readings, allowed, now, alarms]);
  useEffect(() => {
    const next = Math.min(...live.flatMap(({ gap, binding, reading }) => (reading && (gap === null || gap === 'noScale') ? [expires(binding, reading)] : [])));
    if (next === Infinity) return;
    const timer = window.setTimeout(() => tick(Date.now()), Math.max(0, next - Date.now()) + 1);
    return () => window.clearTimeout(timer);
  }, [live]);
  return live;
}

/** What the shape says: a tank without a scale has no level to show. */
export const lookOf = ({ state, gap }: Pick<LiveEquipment, 'state' | 'gap'>): ScadaState => (gap === 'noScale' && state !== 'fault' ? 'unknown' : state);

/** What it does in words, or why that is not known. */
export function equipmentText({ kind, state, gap, fill, reading }: LiveEquipment, t: TFunction<'buildings'>): string {
  const fault = state === 'fault' ? t('does_fault') : null;
  if (gap === 'stale') return t('gap_stale', { time: formatDateTime(reading!.occurredTime) });
  if (gap) return [fault, gap === 'notRead' ? t('notRead') : t(`gap_${gap}`)].filter(Boolean).join(' · ');
  if (fill !== undefined) return [fault, t('does_full', { percent: Math.round(fill * 100) })].filter(Boolean).join(' · ');
  return fault ?? t(kind === 'valve' ? (state === 'running' ? 'does_open' : 'does_closed') : state === 'running' ? 'does_running' : 'does_stopped');
}

/** Everything the drawing shows of it, as one sentence for a screen reader. */
export const spokenEquipment = (body: LiveEquipment, room: string | undefined, t: TFunction<'buildings'>) =>
  [body.label, t(`kind_${body.kind}`), room, equipmentText(body, t), body.reading && `${body.reading.name} ${readingText(body.reading)}`].filter(Boolean).join(', ');
