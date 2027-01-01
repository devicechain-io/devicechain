// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the equipment of a published plan does now. The rules that turn a number into a state are those of
// the dashboard symbols. What they cannot know is said here: how old a reading may be, and why there is none.
import { useEffect, useMemo, useState } from 'react';
import i18n, { type TFunction } from 'i18next';
import { readScadaSymbol, type FlowDirection, type ScadaState, type Threshold } from '@devicechain/widgets/scada';
import type { Alarm } from '@/lib/api/alarms';
import { formatDateTime } from '@/lib/format';
import { pipeWay, type Equipment, type Metres3, type Pipe, type Route } from './equipment';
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

/** Published pipes keep their readings even when both ends and the route are withheld. */
export type PublishedPipe = Omit<Pipe, 'from' | 'to' | 'bends' | 'binding'> & {
  from: Pipe['from'] | null;
  to: Pipe['to'] | null;
  bends: Pipe['bends'] | null;
  binding: Binding;
};

/** Why its state is not known, or a tank's level. */
export type Gap = 'noDevice' | 'withheld' | 'notRead' | 'failed' | 'noNumber' | 'future' | 'stale' | 'noScale';

interface Live {
  state: ScadaState;
  gap: Gap | null;
  /** Its last reading, also when that is too old to say anything about now. */
  reading?: Reading;
  alarms: readonly Alarm[];
}

export interface LiveEquipment extends PublishedEquipment, Live {
  /** How full a tank is, 0 to 1. */
  fill?: number;
}

/** It is in no room of its own: it can lead through several. */
export interface LivePipe extends PublishedPipe, Live {
  kind: 'pipe';
  roomKey?: undefined;
  /** Forward is from `from` to `to`. */
  flow: FlowDirection;
}
/** What can be chosen beside rooms and devices. No two of a plan have the same key. */
export type LivePiece = LiveEquipment | LivePipe;

/** The clocks of a device and of this browser may differ by so much. */
const CLOCKS_MS = 60_000;

/** Up to when a reading speaks for now. */
const expires = ({ staleAfterSeconds }: Binding, { occurredTime }: Reading) => Date.parse(occurredTime) + staleAfterSeconds * 1000;

/** The part of a live piece that a draft can show without a place, a route or alarms. */
export interface SymbolState extends Omit<Live, 'alarms'> {
  kind: LivePiece['kind'];
  flow: FlowDirection;
  fill?: number;
  level?: Threshold['level'];
}

interface Now { readings: Reading[] | 'failed' | undefined; allowed: boolean; now: number; alarms?: readonly Alarm[] }

/** What the linked metric says now, by the rules for this kind, or why it says nothing. */
function readBinding(kind: LivePiece['kind'], binding: Binding, { readings, allowed, now }: Now): SymbolState {
  const unknown = (gap: Gap, reading?: Reading) => ({ kind, state: 'unknown' as const, flow: 'none' as const, gap, reading });
  if (!binding.device) return unknown('noDevice');
  if (!allowed) return unknown('withheld');
  if (!readings) return unknown('notRead');
  if (readings === 'failed') return unknown('failed');
  // Exactly the metric it was linked to: another one of the device says nothing about it.
  const reading = readings.find(({ name }) => name === binding.metricKey);
  if (!reading || reading.value === null) return unknown('noNumber', reading);
  if (Date.parse(reading.occurredTime) > now + CLOCKS_MS) return unknown('future', reading);
  if (!(now < expires(binding, reading))) return unknown('stale', reading);
  return { ...readValue(kind, binding, reading.value), reading };
}

/** A sample has a value but no device time. Both it and a current reading drive the same symbol. */
export function readValue(kind: LivePiece['kind'], binding: Binding, value: number): SymbolState {
  const { onAt, thresholds, min, max } = binding;
  const { state, flow, band } = readScadaSymbol(kind, value, { onAt, thresholds });
  const symbol = { kind, state, flow, level: band?.level, gap: null };
  if (kind !== 'tank') return symbol;
  if (min === undefined || max === undefined || !(min < max)) return { ...symbol, gap: 'noScale' };
  return { ...symbol, fill: Math.min(1, Math.max(0, (value - min) / (max - min))) };
}

export function readEquipment(body: PublishedEquipment, at: Now): LiveEquipment {
  const { state, gap, reading, fill } = readBinding(body.kind, body.binding, at);
  return { ...body, state, gap, reading, fill, alarms: at.alarms ?? [] };
}

export const readPipe = (pipe: PublishedPipe, at: Now): LivePipe => ({ ...pipe, ...readBinding('pipe', pipe.binding, at), kind: 'pipe', alarms: at.alarms ?? [] });

/** Only a complete route can be drawn or picked on the plan. */
export function hasRoute<P extends PublishedPipe>(pipe: P): pipe is P & Route {
  return !!pipe.from && !!pipe.to && !!pipe.bends;
}

/** Its whole way from port to port, also when its equipment is turned. Null when any of it is not known: half a pipe is not drawn. */
export function pipePath(pipe: PublishedPipe, equipment: readonly PublishedEquipment[]): Metres3[] | null {
  if (!hasRoute(pipe)) return null;
  const way = pipeWay(pipe, equipment.flatMap((body) => (body.base ? [{ ...body, base: body.base }] : [])));
  return way.length === pipe.bends.length + 2 ? way : null;
}

function useReadingClock(readings: Readings | Now['readings']) {
  const [now, tick] = useState(() => Date.now());
  const [seen, see] = useState(readings);
  if (seen !== readings) { see(readings); tick(Date.now()); }
  return [now, tick] as const;
}

const expiryOf = (binding: Binding, { gap, reading }: Pick<Live, 'gap' | 'reading'>) =>
  reading && (gap === null || gap === 'noScale') ? expires(binding, reading) : Infinity;

function useExpiry(next: number, tick: (now: number) => void) {
  useEffect(() => {
    if (next === Infinity) return;
    const timer = window.setTimeout(() => tick(Date.now()), Math.max(0, next - Date.now()) + 1);
    return () => window.clearTimeout(timer);
  }, [next, tick]);
}

/** The editor takes one snapshot. It can still go stale while the settings are being edited. */
export function useBindingReading(kind: LivePiece['kind'], binding: Binding, readings: Now['readings'], allowed: boolean) {
  const [now, tick] = useReadingClock(readings);
  const piece = readBinding(kind, binding, { readings, allowed, now });
  useExpiry(expiryOf(binding, piece), tick);
  return piece;
}

/** Reads all of it, and again at the moment the next reading becomes too old: the server is asked only once a minute. */
function useLive<P extends { binding: Binding }, L extends P & Live>(pieces: readonly P[], read: (piece: P, at: Now) => L, readings: Readings, allowed: boolean, alarms: ReadonlyMap<string, Alarm[]> | undefined): L[] {
  const [now, tick] = useReadingClock(readings);
  const live = useMemo(() => pieces.map((piece) => {
    const token = piece.binding.device?.token ?? '';
    return read(piece, { readings: readings.get(token), allowed, now, alarms: alarms?.get(token) });
  }), [pieces, read, readings, allowed, now, alarms]);
  useExpiry(Math.min(...live.map((piece) => expiryOf(piece.binding, piece))), tick);
  return live;
}

export const useLiveEquipment = (equipment: readonly PublishedEquipment[], readings: Readings, allowed: boolean, alarms: ReadonlyMap<string, Alarm[]> | undefined) => useLive(equipment, readEquipment, readings, allowed, alarms);
export const useLivePipes = (pipes: readonly PublishedPipe[], readings: Readings, allowed: boolean, alarms: ReadonlyMap<string, Alarm[]> | undefined) => useLive(pipes, readPipe, readings, allowed, alarms);

/** What the shape says: a tank without a scale has no level to show. */
export const lookOf = ({ state, gap }: Pick<LiveEquipment, 'state' | 'gap'>): ScadaState => (gap === 'noScale' && state !== 'fault' ? 'unknown' : state);

/** A tank's level, as the language writes a percentage. */
export const levelText = (fill: number) => new Intl.NumberFormat(i18n.resolvedLanguage ?? 'en', { style: 'percent' }).format(fill);

/** What it does in words, or why that is not known. */
export function equipmentText(piece: LivePiece | SymbolState, t: TFunction<'buildings'>): string {
  const { kind, state, gap, reading } = piece;
  const fault = state === 'fault' ? t('does_fault') : null;
  if (gap === 'stale') return t('gap_stale', { time: formatDateTime(reading!.occurredTime) });
  if (gap) return [fault, gap === 'notRead' ? t('notRead') : t(`gap_${gap}`)].filter(Boolean).join(' · ');
  if (kind === 'pipe') return [fault, t(`flow_${piece.flow}`)].filter(Boolean).join(' · ');
  const { fill } = piece;
  if (fill !== undefined) return [fault, t('does_full', { level: levelText(fill) })].filter(Boolean).join(' · ');
  return fault ?? t(kind === 'valve' ? (state === 'running' ? 'does_open' : 'does_closed') : state === 'running' ? 'does_running' : 'does_stopped');
}

/** From where to where a pipe leads, in the direction it was drawn. */
export function pipeBetween({ from, to }: Pick<PublishedPipe, 'from' | 'to'>, equipment: readonly Pick<PublishedEquipment, 'key' | 'label'>[], t: TFunction<'buildings'>): string {
  if (!from || !to) return t('pipeEndsWithheld');
  const [a, b] = [from, to].map((end) => equipment.find(({ key }) => key === end.equipmentKey)?.label ?? '—');
  return t('pipeBetween', { from: a, to: b });
}

/** Everything the drawing shows of it, as one sentence for a screen reader. `place` is its room, or where a pipe leads. */
export const spokenEquipment = (body: LivePiece, place: string | undefined, t: TFunction<'buildings'>) =>
  [body.label, t(`kind_${body.kind}`), place, equipmentText(body, t), body.reading && `${body.reading.name} ${readingText(body.reading)}`].filter(Boolean).join(', ');
