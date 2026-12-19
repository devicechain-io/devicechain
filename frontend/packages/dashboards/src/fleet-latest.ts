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
//     answer (a refusal too: a card that is told no does not ask again at once), is answered once;
//   - different questions run ONE AFTER ANOTHER through this reader, never side by side;
//   - every attempt has a client deadline and is aborted when it passes, so a request that never
//     answers releases the line instead of holding every other card behind it;
//   - FLEET_BUSY (another viewer's total, or another tab's) is retried a few times with exponential
//     backoff and jitter, and each retry goes to the END of the line after its wait: the wait never
//     holds the line;
//   - work nobody wants is not done: a card that leaves (or a tab that is hidden, or a viewer that
//     signed out) takes its queued question with it, and a question is checked again when it is
//     dispatched, not only when it was asked;
//   - the answers belong to the VIEWER (tenant, who, what they may see): when the viewer changes,
//     the held answers are dropped, what was asked for the old viewer is cancelled, and an answer
//     that arrives late is ignored -- one viewer's total is never handed to another;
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
// The longest one attempt may take. The server gives a total five seconds; this leaves it room and
// the network its own, and no more: a total that has not answered by then is not coming.
export const FLEET_DEADLINE_MS = 8_000;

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
  | 'UNAVAILABLE'
  // Not a refusal: nobody wants the answer any more (the card left, the tab is hidden, the viewer
  // changed). A caller that gets it changes nothing on screen.
  | 'CANCELLED';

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
  // Every visible device is in exactly one of the three: a coverage whose parts do not add up
  // (one contributor of fifty with nothing stale or missing reads as complete) is not a coverage.
  if (c.contributing + c.stale + c.missing !== c.visibleMembers) return null;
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

const CANCELLED: FleetLatestOutcome = { ok: false, code: 'CANCELLED', retry: 'later' };

export interface FleetReadOptions {
  // Aborted when the caller no longer wants the answer (its card left).
  signal?: AbortSignal;
  // Asked again when the question is dispatched: false skips it (a hidden tab, a paused card).
  wanted?: () => boolean;
}

export interface FleetReaderOptions {
  // The one network read; rejects with the server's error. It should honour the signal: the reader
  // aborts it at the deadline and releases the line either way.
  fetch: (request: FleetLatestRequest, signal: AbortSignal) => Promise<unknown>;
  // Who is asking: a key that changes when the tenant, the user or what they may see changes, or
  // null when signed out. Absent, every read belongs to one anonymous viewer.
  viewer?: () => Promise<string | null>;
  now?: () => number;
  // A number in [0, 1).
  random?: () => number;
  // How long an answer (or refusal) is shared (default FLEET_REFRESH_FLOOR_MS).
  floorMs?: number;
  // The longest one attempt may take (default FLEET_DEADLINE_MS).
  deadlineMs?: number;
  // How many times FLEET_BUSY is retried, and the first and longest wait.
  busyRetries?: number;
  busyBaseMs?: number;
  busyCapMs?: number;
}

interface Waiter {
  resolve: (outcome: FleetLatestOutcome) => void;
  wanted?: () => boolean;
}

interface Job {
  key: string;
  request: FleetLatestRequest;
  epoch: number;
  waiters: Set<Waiter>;
  notBefore: number;
  retries: number;
  // Cancels the attempt in flight (aborts it and releases the line).
  cancel?: () => void;
}

export class FleetLatestReader {
  private readonly now: () => number;
  private readonly random: () => number;
  private readonly floorMs: number;
  private readonly deadlineMs: number;
  private readonly busyRetries: number;
  private readonly busyBaseMs: number;
  private readonly busyCapMs: number;
  // Every question being asked, queued or running, by key.
  private readonly jobs = new Map<string, Job>();
  // The line: jobs not running, in the order they will be tried.
  private queue: Job[] = [];
  private running: Job | undefined;
  private wake: ReturnType<typeof setTimeout> | undefined;
  // The last settled outcome of each question and when.
  private settled = new Map<string, { at: number; outcome: FleetLatestOutcome }>();
  // The viewer the held answers belong to, and how many viewers this reader has had.
  private viewerKey: string | null | undefined;
  private epoch = 0;

  constructor(private readonly config: FleetReaderOptions) {
    this.now = config.now ?? Date.now;
    this.random = config.random ?? Math.random;
    this.floorMs = config.floorMs ?? FLEET_REFRESH_FLOOR_MS;
    this.deadlineMs = config.deadlineMs ?? FLEET_DEADLINE_MS;
    this.busyRetries = config.busyRetries ?? 4;
    this.busyBaseMs = config.busyBaseMs ?? 1_000;
    this.busyCapMs = config.busyCapMs ?? 10_000;
  }

  // Who is asking now (null: signed out). A change of viewer is noticed here, so every caller that
  // asks drops what belonged to the one before.
  async viewer(): Promise<string | null> {
    let key: string | null;
    try {
      key = this.config.viewer ? await this.config.viewer() : 'anonymous';
    } catch {
      key = null;
    }
    if (this.viewerKey !== undefined && key !== this.viewerKey) this.reset();
    this.viewerKey = key;
    return key;
  }

  // The viewer changed: nothing held or asked for the old one may reach the new one.
  private reset(): void {
    this.epoch++;
    this.settled = new Map();
    const stale = [...this.jobs.values()];
    this.jobs.clear();
    this.queue = [];
    for (const job of stale) this.abandon(job);
    if (this.wake) clearTimeout(this.wake);
    this.wake = undefined;
  }

  // Resolves every waiter of a job as cancelled and stops its attempt.
  private abandon(job: Job): void {
    const waiters = [...job.waiters];
    job.waiters.clear();
    for (const w of waiters) w.resolve(CANCELLED);
    job.cancel?.();
  }

  async read(request: FleetLatestRequest, options: FleetReadOptions = {}): Promise<FleetLatestOutcome> {
    if (options.signal?.aborted) return CANCELLED;
    const viewer = await this.viewer();
    // Signed out: nothing to ask on anyone's behalf.
    if (viewer === null || options.signal?.aborted) return CANCELLED;
    const key = fleetRequestKey(request);
    const held = this.settled.get(key);
    if (held && this.now() - held.at < this.floorMs) return held.outcome;
    return new Promise<FleetLatestOutcome>((resolve) => {
      const waiter: Waiter = { resolve, wanted: options.wanted };
      let job = this.jobs.get(key);
      if (!job) {
        job = { key, request, epoch: this.epoch, waiters: new Set(), notBefore: 0, retries: 0 };
        this.jobs.set(key, job);
        this.queue.push(job);
      }
      job.waiters.add(waiter);
      const joined = job;
      options.signal?.addEventListener(
        'abort',
        () => {
          if (!joined.waiters.delete(waiter)) return;
          resolve(CANCELLED);
          if (joined.waiters.size === 0) this.drop(joined);
        },
        { once: true },
      );
      this.pump();
    });
  }

  // Nobody wants this job any more: out of the line, or its attempt aborted.
  private drop(job: Job): void {
    if (this.jobs.get(job.key) === job) this.jobs.delete(job.key);
    this.queue = this.queue.filter((j) => j !== job);
    job.cancel?.();
  }

  // The wait before retry n (0-based): exponential, capped, then spread over [50%, 100%] so several
  // viewers that were refused together do not come back together.
  backoffMs(n: number): number {
    const ceiling = Math.min(this.busyCapMs, this.busyBaseMs * 2 ** n);
    return Math.round(ceiling * (0.5 + 0.5 * this.random()));
  }

  // Starts the next question that is due, if the line is free; otherwise (or when none is due yet)
  // arranges to look again.
  private pump(): void {
    if (this.running) return;
    if (this.wake) clearTimeout(this.wake);
    this.wake = undefined;
    const now = this.now();
    const due = this.queue.find((j) => j.notBefore <= now);
    if (!due) {
      if (this.queue.length === 0) return;
      const next = Math.min(...this.queue.map((j) => j.notBefore));
      this.wake = setTimeout(() => this.pump(), Math.max(0, next - now));
      return;
    }
    this.queue = this.queue.filter((j) => j !== due);
    void this.dispatch(due);
  }

  private async dispatch(job: Job): Promise<void> {
    this.running = job;
    try {
      // Checked now, not when it was asked: a card may have been hidden or paused since.
      for (const w of [...job.waiters]) {
        if (w.wanted && !w.wanted()) {
          job.waiters.delete(w);
          w.resolve(CANCELLED);
        }
      }
      if (job.waiters.size === 0) {
        if (this.jobs.get(job.key) === job) this.jobs.delete(job.key);
        return;
      }
      // The viewer may have changed while the job waited its turn.
      await this.viewer();
      if (job.epoch !== this.epoch) return;
      let outcome = await this.attempt(job);
      // The answer of a viewer that has since gone is not an answer.
      await this.viewer();
      if (job.epoch !== this.epoch || job.waiters.size === 0) outcome = CANCELLED;
      if (outcome.ok === false && outcome.code === 'CANCELLED') {
        if (this.jobs.get(job.key) === job) this.jobs.delete(job.key);
        this.abandon(job);
        return;
      }
      if (!outcome.ok && outcome.code === 'FLEET_BUSY' && job.retries < this.busyRetries) {
        // Back of the line, after its wait: it must not hold the questions behind it.
        job.notBefore = this.now() + this.backoffMs(job.retries);
        job.retries++;
        job.cancel = undefined;
        this.queue.push(job);
        return;
      }
      this.settled.set(job.key, { at: this.now(), outcome });
      if (this.jobs.get(job.key) === job) this.jobs.delete(job.key);
      const waiters = [...job.waiters];
      job.waiters.clear();
      for (const w of waiters) w.resolve(outcome);
    } finally {
      this.running = undefined;
      this.pump();
    }
  }

  // One attempt, bounded by the deadline: resolved by the answer, the failure, the deadline or a
  // cancel, whichever is first. The fetch is aborted in the last two, and the line is released even
  // by a transport that ignores the signal.
  private attempt(job: Job): Promise<FleetLatestOutcome> {
    return new Promise<FleetLatestOutcome>((resolve) => {
      const controller = new AbortController();
      let done = false;
      const finish = (outcome: FleetLatestOutcome) => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        job.cancel = undefined;
        resolve(outcome);
      };
      const timer = setTimeout(() => {
        controller.abort();
        finish(refused('UNAVAILABLE'));
      }, this.deadlineMs);
      job.cancel = () => {
        controller.abort();
        finish(CANCELLED);
      };
      let pending: Promise<unknown>;
      try {
        pending = this.config.fetch(job.request, controller.signal);
      } catch (err) {
        finish(refused(fleetRefusalCode(err)));
        return;
      }
      pending.then(
        (raw) => {
          const value = readFleetLatest(raw);
          finish(value ? { ok: true, value } : refused('UNAVAILABLE'));
        },
        (err) => finish(refused(fleetRefusalCode(err))),
      );
    });
  }
}
