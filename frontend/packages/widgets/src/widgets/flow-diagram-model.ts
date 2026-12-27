// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What a flow diagram adds up. Every figure is what a device's own readings give: a part is never scaled
// to fit its parent, and what the parts do not explain stays a flow of its own.

import type { MeasurementBucket } from '@devicechain/dashboards';

import { bucketValue } from '../reading-options';
import { FLOW_READINGS, MAX_FLOW_ENTRIES, MAX_FLOW_LEVELS, type FlowReading } from './flow-diagram-limits';

export interface FlowEntry {
  name: string;
  deviceToken: string;
  measurement: string;
  parent?: string;
  reads: FlowReading;
}

export type FlowProblem =
  | { kind: 'incomplete'; at: number }
  | { kind: 'many' }
  | { kind: 'duplicate' | 'parent' | 'cycle' | 'deep'; name: string };

/** The authored entries, or the first thing wrong with them. */
export function flowEntries(value: unknown): FlowEntry[] | FlowProblem {
  const entries: FlowEntry[] = [];
  // Never cut short: a part left out would look like something unaccounted.
  if (Array.isArray(value) && value.length > MAX_FLOW_ENTRIES) return { kind: 'many' };
  for (const [i, raw] of (Array.isArray(value) ? value : []).entries()) {
    const text = (key: string) => {
      const found = (raw as Record<string, unknown> | null)?.[key];
      return typeof found === 'string' ? found.trim() : '';
    };
    const [name, deviceToken, measurement] = [text('name'), text('deviceToken'), text('measurement')];
    if (!name || !deviceToken || !measurement) return { kind: 'incomplete', at: i + 1 };
    if (entries.some((entry) => entry.name === name)) return { kind: 'duplicate', name };
    entries.push({ name, deviceToken, measurement, parent: text('parent') || undefined, reads: FLOW_READINGS.find((r) => r === text('reads')) ?? 'amount' });
  }
  const byName = new Map(entries.map((entry) => [entry.name, entry]));
  for (const entry of entries) {
    const above = new Set([entry.name]);
    for (let at = entry; at.parent !== undefined; ) {
      const next = byName.get(at.parent);
      if (!next) return { kind: 'parent', name: at.name };
      if (above.has(next.name)) return { kind: 'cycle', name: next.name };
      above.add(next.name);
      at = next;
    }
    if (above.size > MAX_FLOW_LEVELS) return { kind: 'deep', name: entry.name };
  }
  return entries;
}

export interface FlowAmount {
  /** Absent when the readings give no amount; `why` then says what is wrong with them. */
  amount?: number;
  why?: 'none' | 'one' | 'reset' | 'negative' | 'failed';
  /** The part of the time range the readings cover, from 0 to 1. */
  covered: number;
}

/**
 * What one entry's readings add up to between `from` and `to`. A device's usual time between readings is
 * the median one. A silence of more than twice that is time not covered.
 */
export function flowAmount(
  buckets: readonly MeasurementBucket[], { measurement, reads }: Pick<FlowEntry, 'measurement' | 'reads'>, from: number, to: number, intervalSeconds: number,
): FlowAmount {
  const rows = buckets.filter(({ name, count }) => name === measurement && count !== 0)
    .map((bucket) => ({ bucket, at: Math.max(from, Date.parse(bucket.bucketStart)) }))
    .sort((a, b) => a.at - b.at);
  if (rows.some(({ at }) => !(at < to))) throw new Error('Invalid measurement bucket');
  if (rows.length === 0) return { why: 'none', covered: 0 };
  const steps = rows.slice(1).map(({ at }, i) => at - rows[i]!.at).sort((a, b) => a - b);
  const usual = steps[Math.floor(steps.length / 2)] ?? intervalSeconds * 1000;
  // How long each bucket stands for: until the next one, or for the usual time before a silence.
  const holds = rows.map(({ at }, i) => {
    const until = (rows[i + 1]?.at ?? to) - at;
    const lead = i === 0 && at - from <= 2 * usual ? at - from : 0;
    return lead + (until <= 2 * usual ? until : usual);
  });
  const covered = Math.min(1, holds.reduce((sum, hold) => sum + hold, 0) / (to - from));
  let amount: number;
  if (reads === 'total') {
    if (rows.length === 1 && rows[0]!.bucket.count === 1) return { why: 'one', covered };
    // A counter only rises, so any fall is a restart or another counter, and the difference means nothing.
    if (rows.some(({ bucket }, i) => i > 0 && bucketValue(bucket, 'min')! < bucketValue(rows[i - 1]!.bucket, 'max')!)) return { why: 'reset', covered };
    amount = bucketValue(rows[rows.length - 1]!.bucket, 'max')! - bucketValue(rows[0]!.bucket, 'min')!;
  } else {
    amount = rows.reduce((sum, { bucket }, i) => sum + (reads === 'rate'
      ? bucketValue(bucket, 'avg')! * (holds[i]! / 3_600_000) : bucketValue(bucket, 'sum')!), 0);
  }
  return amount < 0 ? { why: 'negative', covered } : { amount, covered };
}

export interface FlowNode extends FlowAmount {
  name: string;
  /** What this node is a part of. */
  parent?: string;
  level: number;
  /** Not an entry: the part of its parent that no entry explains. */
  rest?: boolean;
  /** What its readable parts add up to. Absent when it has none. */
  parts?: number;
  /** A part, or this entry itself, has readings missing: what is left over may be only that. */
  incomplete: boolean;
}

const WHOLE = 0.995;
export const isPartial = ({ covered, rest }: Pick<FlowNode, 'covered' | 'rest'>) => !rest && covered < WHOLE;

/** Every node, each parent directly before its parts. */
export function flowNodes(entries: readonly FlowEntry[], amounts: ReadonlyMap<string, FlowAmount>): FlowNode[] {
  const nodes: FlowNode[] = [];
  const add = (entry: FlowEntry, level: number): FlowNode => {
    const own = amounts.get(entry.name)!;
    const node: FlowNode = { ...own, name: entry.name, parent: entry.parent, level, incomplete: own.amount === undefined || isPartial(own) };
    nodes.push(node);
    const parts = entries.filter(({ parent }) => parent === entry.name);
    if (parts.length === 0) return node;
    node.parts = 0;
    for (const part of parts) {
      const found = add(part, level + 1);
      node.parts += found.amount ?? 0;
      if (found.amount === undefined || isPartial(found)) node.incomplete = true;
    }
    if (node.amount === undefined) return node;
    const left = node.amount - node.parts;
    // Adding fractions leaves dust that is not a flow.
    if (left > node.amount * 1e-9) {
      nodes.push({ name: entry.name, parent: entry.name, level: level + 1, rest: true, amount: left, covered: 1, incomplete: node.incomplete });
    }
    return node;
  };
  for (const entry of entries) if (entry.parent === undefined) add(entry, 0);
  return nodes;
}

/** How far the parts of an entry go beyond what the entry itself measured. */
export function flowExcess({ amount, parts }: FlowNode): number | undefined {
  return amount !== undefined && parts !== undefined && parts - amount > parts * 1e-9 ? parts - amount : undefined;
}

export interface FlowBox {
  node: FlowNode;
  y: number;
  height: number;
  /** Where the flow leaves its parent. */
  fromY?: number;
}

const SLOT = 18;
const GAP = 4;

/**
 * Places the nodes in `height`, or in as much as their labels need. One scale serves the whole diagram,
 * so the same thickness is the same amount everywhere.
 */
export function flowLayout(nodes: readonly FlowNode[], height: number): { boxes: FlowBox[]; height: number } {
  const partsOf = (i: number) => {
    const found: number[] = [];
    for (let j = i + 1; j < nodes.length && nodes[j]!.level > nodes[i]!.level; j++) if (nodes[j]!.level === nodes[i]!.level + 1) found.push(j);
    return found;
  };
  const roots = nodes.flatMap(({ level }, i) => (level === 0 ? [i] : []));
  const thick = (i: number, scale: number) => (nodes[i]!.amount ?? nodes[i]!.parts ?? 0) * scale;
  const slot = (i: number, scale: number): number => Math.max(SLOT, thick(i, scale), stack(partsOf(i), scale));
  const stack = (of: number[], scale: number) => of.reduce((sum, i) => sum + slot(i, scale), 0) + GAP * Math.max(0, of.length - 1);
  const room = Math.max(height, stack(roots, 0));
  let low = 0;
  let high = room / Math.max(...nodes.map(({ amount, parts }) => Math.max(amount ?? 0, parts ?? 0)), Number.MIN_VALUE);
  if (!Number.isFinite(high)) high = 0;
  for (let i = 0; i < 40; i++) {
    const middle = (low + high) / 2;
    if (stack(roots, middle) <= room) low = middle;
    else high = middle;
  }
  const boxes: FlowBox[] = Array(nodes.length);
  const place = (of: number[], top: number, parent?: FlowBox) => {
    let y = top;
    let from = parent?.y ?? 0;
    for (const i of of) {
      const box = { node: nodes[i]!, y, height: thick(i, low), ...(parent ? { fromY: from } : {}) };
      boxes[i] = box;
      place(partsOf(i), y, box);
      y += slot(i, low) + GAP;
      from += box.height;
    }
  };
  place(roots, 0);
  return { boxes, height: room };
}
