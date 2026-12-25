// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The staged part of a new rollout: what the form holds, what is wrong with it, and the request it
// becomes. The service validates the same plan again; these checks exist so that a plan it would
// refuse is refused here, beside the field that is wrong.

import type { UpdateRolloutCohortInput, UpdateRolloutWindowInput } from '@/gql/update-management/graphql';
import { formatDateTime } from '@/components/ui/date-time-value';
import { browserTimeZone, newSlot, slotProblems, type SlotDraft } from '@/routes/maintenance-windows/slots';

/** The service's bound on cohorts, the closing one included. */
export const MAX_COHORTS = 20;
export const MAX_RATE_MINUTES = 1440;
export const MAX_RATE_SAMPLES = 10_000;

/** The service's bound on the dates a window lists. */
export const MAX_HOLIDAYS = 400;

/** A closed date as this language writes it. */
export const holidayText = (date: string, locale: string) => formatDateTime(date, 'date', locale);

/** When the rollout may work. `startAt` is a wall-clock time in this browser's zone, '' for none. */
export interface ScheduleDraft {
  startAt: string;
  windowed: boolean;
  timezone: string;
  useDeviceTimezone: boolean;
  slots: SlotDraft[];
  holidays: string[];
}

export function newSchedule(): ScheduleDraft {
  return { startAt: '', windowed: false, timezone: browserTimeZone(), useDeviceTimezone: false, slots: [newSlot()], holidays: [] };
}

export function scheduleOk(s: ScheduleDraft): boolean {
  return !s.windowed || slotProblems(s.slots).ok;
}

/** The request's schedule fields. Call it only when `scheduleOk`. */
export function buildSchedule(s: ScheduleDraft): { startAt?: string; window?: UpdateRolloutWindowInput } {
  return {
    startAt: s.startAt ? new Date(s.startAt).toISOString() : undefined,
    window: s.windowed
      ? {
          timezone: s.timezone,
          useDeviceTimezone: s.useDeviceTimezone,
          slots: s.slots.map(({ day, start, duration }) => ({ day, start, durationMinutes: Number(duration) })),
          holidays: s.holidays,
        }
      : undefined,
  };
}

/** One cohort before the closing one, which always covers every remaining device. */
export interface CohortDraft {
  id: number;
  /** 'group' names the members of a device group; 'percentage' is cumulative over the fleet. */
  kind: 'group' | 'percentage';
  name: string;
  groupToken: string;
  percentage: number;
  approval: boolean;
}

export type CohortProblem = 'cohortNameNeeded' | 'cohortNameTaken' | 'cohortGroupNeeded' | 'cohortGroupTaken' | 'cohortPercentInvalid';

/** Named canaries come before percentages, so a canary is inserted after the last one. */
export function addCohort(cohorts: CohortDraft[], kind: CohortDraft['kind'], nameOf: (position: number) => string): CohortDraft[] {
  const id = Math.max(0, ...cohorts.map((c) => c.id)) + 1;
  let position = cohorts.filter((c) => c.kind === kind).length + 1;
  while (cohorts.some((c) => c.name.trim() === nameOf(position))) position++;
  const name = nameOf(position);
  const percentage = kind === 'percentage' ? Math.min(99, (cohorts[cohorts.length - 1]?.percentage || 5) * 2) : 0;
  const added: CohortDraft = { id, kind, name, groupToken: '', percentage, approval: true };
  const at = kind === 'group' ? cohorts.filter((c) => c.kind === 'group').length : cohorts.length;
  return [...cohorts.slice(0, at), added, ...cohorts.slice(at)];
}

/** The first problem of each cohort, by position; undefined where there is none. */
export function cohortProblems(cohorts: CohortDraft[], closingName: string): (CohortProblem | undefined)[] {
  return cohorts.map((c, i) => {
    const name = c.name.trim();
    if (!name || new TextEncoder().encode(name).length > 128) return 'cohortNameNeeded';
    if (name === closingName || cohorts.slice(0, i).some((o) => o.name.trim() === name)) return 'cohortNameTaken';
    if (c.kind === 'group') {
      if (!c.groupToken) return 'cohortGroupNeeded';
      return cohorts.slice(0, i).some((o) => o.groupToken === c.groupToken) ? 'cohortGroupTaken' : undefined;
    }
    const before = Math.max(0, ...cohorts.slice(0, i).map((o) => o.percentage));
    return c.percentage > before && c.percentage < 100 ? undefined : 'cohortPercentInvalid';
  });
}

/** A canary group that cannot be used: a stable key and the names its message carries. */
export class CanaryError extends Error {
  constructor(
    readonly key: 'canaryEmpty' | 'canaryOutside' | 'canaryRepeated',
    readonly values: { group: string; device?: string },
  ) {
    super(key);
  }
}

/**
 * Build the request's cohorts. A canary group is read once, here: the plan stores its current
 * members, so the canaries an operator reviewed are the ones that go first. A canary outside the
 * rollout's own group would only be refused at the start, when the draft can no longer be
 * corrected, so it is refused now.
 */
export async function buildCohorts(
  cohorts: CohortDraft[],
  closingName: string,
  fleetGroup: string,
  membersOf: (group: string) => Promise<string[]>,
): Promise<UpdateRolloutCohortInput[]> {
  const fleet = cohorts.some((c) => c.kind === 'group') ? new Set(await membersOf(fleetGroup)) : new Set<string>();
  const used = new Set<string>();
  const out: UpdateRolloutCohortInput[] = [];
  for (const c of cohorts) {
    const base = { name: c.name.trim(), manualPromotion: c.approval };
    if (c.kind === 'percentage') {
      out.push({ ...base, percentage: c.percentage });
      continue;
    }
    const deviceTokens = await membersOf(c.groupToken);
    if (deviceTokens.length === 0) throw new CanaryError('canaryEmpty', { group: c.groupToken });
    for (const device of deviceTokens) {
      if (!fleet.has(device)) throw new CanaryError('canaryOutside', { group: c.groupToken, device });
      if (used.has(device)) throw new CanaryError('canaryRepeated', { group: c.groupToken, device });
      used.add(device);
    }
    out.push({ ...base, deviceTokens });
  }
  return [...out, { name: closingName, percentage: 100 }];
}
