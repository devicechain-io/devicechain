// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A fleet total's read: ONE measurement totalled over the devices of a group, a device type or a
// customer that the viewer may see (device-state's fleetLatestMeasurement).
//
// The server runs ONE fleet total per tenant at a time and refuses the next with FLEET_BUSY. A
// board with several fleet cards, and several viewers of it, is the normal case, so the reads are
// shaped here and not left to every card:
//
//   - the same question asked while it is in flight, or within FLEET_REFRESH_FLOOR_MS of its last
//     good answer, is answered once (a hub never asks the same total twice in a window);
//   - different questions run ONE AFTER ANOTHER through this reader, never side by side;
//   - FLEET_BUSY (another viewer's total, or another tab's) is retried a few times with exponential
//     backoff and jitter, then given up on until the card's next refresh;
//   - a refusal that cannot change by asking again (a target over the limit, mixed units, no
//     access) is NEVER retried, and says so (`retry: 'never'`), so a card stops asking.
//
// Every outcome is a value of FleetLatestOutcome, never a thrown error and never a partial number:
// a failed read cannot be mistaken for a figure by a caller that forgets to check.

import { errorCode, isForbiddenError } from '@devicechain/client';

import type { FleetTarget } from './types';

// The least often one fleet total is asked again, and the cadence a card refreshes at. A total is
// the latest reading of up to 20,000 devices, computed under a one-at-a-time lock, so asking more
// often than twice a minute buys nothing a reading interval of that order can show and costs every
// other viewer of the tenant a FLEET_BUSY. A minute is the cadence; thirty seconds is the floor no
// card (and no hub) goes under.
export const FLEET_REFRESH_FLOOR_MS = 30_000;
export const FLEET_REFRESH_MS = 60_000;

// What a card asks of the server.
export interface FleetLatestRequest {
  target: FleetTarget;
  // The exact measurement name.
  name: string;
  // A reading older than this does not count: it is "stale" in the coverage.
  maxAgeSeconds: number;
}

export interface FleetCoverage {
  // The devices of the target the viewer may see now.
  visibleMembers: number;
  // Those with a numeric reading no older than the maximum age.
  contributing: number;
  // Those whose reading is older.
  stale: number;
  // Those with no verifiable numeric reading.
  missing: number;
}

// The totals are null when no device contributes.
export interface FleetLatest {
  sum: number | null;
  average: number | null;
  min: number | null;
  max: number | null;
  count: number;
  unit: string | null;
  // The server's instant at which freshness was judged (RFC 3339).
  asOf: string;
  coverage: FleetCoverage;
}

// The server's stable refusal codes, plus the two the client adds: FORBIDDEN (no access) and
// UNAVAILABLE (the read did not answer, or answered something that is not a total).
export type FleetRefusalCode =
  | 'INVALID_REQUEST'
  | 'FLEET_LIMIT_20000'
  | 'FLEET_MEMBERSHIP_UNVERIFIED'
  | 'FLEET_UNKNOWN_UNIT'
  | 'FLEET_MIXED_UNITS'
  | 'FLEET_INVALID_VALUE'
  | 'FLEET_BUSY'
  | 'FLEET_READ_UNAVAILABLE'
  | 'FORBIDDEN'
  | 'UNSUPPORTED_SERVER'
  | 'UNAVAILABLE';

// 'later': asking again at the next refresh may succeed. 'never': nothing the viewer does at this
// card changes the answer, so it stops asking until its settings change.
export type FleetRetry = 'later' | 'never';

export type FleetLatestOutcome =
  | { ok: true; value: FleetLatest }
  | { ok: false; code: FleetRefusalCode; retry: FleetRetry };

const NEVER: ReadonlySet<FleetRefusalCode> = new Set([
  'INVALID_REQUEST',
  'FLEET_LIMIT_20000',
  'FLEET_UNKNOWN_UNIT',
  'FLEET_MIXED_UNITS',
  'FLEET_INVALID_VALUE',
  'FORBIDDEN',
  'UNSUPPORTED_SERVER',
]);

const KNOWN: ReadonlySet<string> = new Set([
  'INVALID_REQUEST',
  'FLEET_LIMIT_20000',
  'FLEET_MEMBERSHIP_UNVERIFIED',
  'FLEET_UNKNOWN_UNIT',
  'FLEET_MIXED_UNITS',
  'FLEET_INVALID_VALUE',
  'FLEET_BUSY',
  'FLEET_READ_UNAVAILABLE',
  'FORBIDDEN',
]);

// The code a failed read carries. A code this build does not know, and a failure with none (the
// network, a gateway), is UNAVAILABLE: it may pass, so it is tried again at the next refresh. A
// server that predates the field is told apart by its schema error, and is not asked again.
export function fleetRefusalCode(err: unknown): FleetRefusalCode {
  if (isForbiddenError(err)) return 'FORBIDDEN';
  const code = errorCode(err);
  if (code !== null && KNOWN.has(code)) return code as FleetRefusalCode;
  const message = err instanceof Error ? err.message : '';
  if (/cannot query field ["']?fleetLatestMeasurement/i.test(message)) return 'UNSUPPORTED_SERVER';
  return 'UNAVAILABLE';
}

export const fleetRetryOf = (code: FleetRefusalCode): FleetRetry => (NEVER.has(code) ? 'never' : 'later');

const refused = (code: FleetRefusalCode): FleetLatestOutcome => ({ ok: false, code, retry: fleetRetryOf(code) });

const count = (v: unknown): v is number => typeof v === 'number' && Number.isInteger(v) && v >= 0;
const total = (v: unknown): v is number | null => v === null || (typeof v === 'number' && Number.isFinite(v));

// A read that answered must have answered with a total: the right shape, coverage that adds up and
// totals only where something contributed. Anything else is a failed read, not a figure.
export function readFleetLatest(raw: unknown): FleetLatest | null {
  if (typeof raw !== 'object' || raw === null) return null;
  const r = raw as Record<string, unknown>;
  const c = r.coverage as Record<string, unknown> | null | undefined;
  if (typeof c !== 'object' || c === null) return null;
  if (!count(c.visibleMembers) || !count(c.contributing) || !count(c.stale) || !count(c.missing)) return null;
  if (!count(r.count) || typeof r.asOf !== 'string' || r.asOf === '') return null;
  if (!total(r.sum) || !total(r.average) || !total(r.min) || !total(r.max)) return null;
  if (r.unit !== null && typeof r.unit !== 'string') return null;
  if (r.count !== c.contributing) return null;
  if (c.contributing + c.stale + c.missing > c.visibleMembers) return null;
  // Totals exist exactly when something contributed: all four, or none.
  const nulls = [r.sum, r.average, r.min, r.max].filter((v) => v === null).length;
  if (nulls !== (c.contributing === 0 ? 4 : 0)) return null;
  return {
    sum: r.sum,
    average: r.average,
    min: r.min,
    max: r.max,
    count: r.count,
    unit: r.unit,
    asOf: r.asOf,
    coverage: { visibleMembers: c.visibleMembers, contributing: c.contributing, stale: c.stale, missing: c.missing },
  };
}

export const fleetRequestKey = (r: FleetLatestRequest): string => JSON.stringify([r.target.kind, r.target.token, r.name, r.maxAgeSeconds]);

export interface FleetReaderOptions {
  // The one network read; rejects with the server's error.
  fetch: (request: FleetLatestRequest) => Promise<unknown>;
  now?: () => number;
  sleep?: (ms: number) => Promise<void>;
  // A number in [0, 1).
  random?: () => number;
  // How long a good answer is shared (default FLEET_REFRESH_FLOOR_MS).
  floorMs?: number;
  // How many times FLEET_BUSY is retried inside one read, and the first and longest wait.
  busyRetries?: number;
  busyBaseMs?: number;
  busyCapMs?: number;
}

export class FleetLatestReader {
  private readonly now: () => number;
  private readonly sleep: (ms: number) => Promise<void>;
  private readonly random: () => number;
  private readonly floorMs: number;
  private readonly busyRetries: number;
  private readonly busyBaseMs: number;
  private readonly busyCapMs: number;
  private readonly inFlight = new Map<string, Promise<FleetLatestOutcome>>();
  private readonly good = new Map<string, { at: number; value: FleetLatest }>();
  // The tail of the one-at-a-time line every read joins.
  private line: Promise<unknown> = Promise.resolve();

  constructor(private readonly config: FleetReaderOptions) {
    const { now, sleep, random, floorMs, busyRetries, busyBaseMs, busyCapMs } = config;
    this.now = now ?? Date.now;
    this.sleep = sleep ?? ((ms) => new Promise((resolve) => setTimeout(resolve, ms)));
    this.random = random ?? Math.random;
    this.floorMs = floorMs ?? FLEET_REFRESH_FLOOR_MS;
    this.busyRetries = busyRetries ?? 4;
    this.busyBaseMs = busyBaseMs ?? 1_000;
    this.busyCapMs = busyCapMs ?? 10_000;
  }

  read(request: FleetLatestRequest): Promise<FleetLatestOutcome> {
    const key = fleetRequestKey(request);
    const held = this.good.get(key);
    if (held && this.now() - held.at < this.floorMs) return Promise.resolve({ ok: true, value: held.value });
    const running = this.inFlight.get(key);
    if (running) return running;
    const run = this.line.then(() => this.attempt(request, key));
    this.line = run.then(() => undefined, () => undefined);
    this.inFlight.set(key, run);
    const forget = () => this.inFlight.delete(key);
    run.then(forget, forget);
    return run;
  }

  // The wait before retry n (0-based): exponential, capped, then spread over [50%, 100%] so several
  // viewers that were refused together do not come back together.
  backoffMs(n: number): number {
    const ceiling = Math.min(this.busyCapMs, this.busyBaseMs * 2 ** n);
    return Math.round(ceiling * (0.5 + 0.5 * this.random()));
  }

  private async attempt(request: FleetLatestRequest, key: string): Promise<FleetLatestOutcome> {
    for (let n = 0; ; n++) {
      let outcome: FleetLatestOutcome;
      try {
        const value = readFleetLatest(await this.config.fetch(request));
        outcome = value ? { ok: true, value } : refused('UNAVAILABLE');
      } catch (err) {
        outcome = refused(fleetRefusalCode(err));
      }
      if (outcome.ok) {
        this.good.set(key, { at: this.now(), value: outcome.value });
        return outcome;
      }
      if (outcome.code !== 'FLEET_BUSY' || n >= this.busyRetries) return outcome;
      await this.sleep(this.backoffMs(n));
    }
  }
}
