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

/** The request's cohorts. The service reads a canary group's devices when it creates the rollout. */
export function buildCohorts(cohorts: CohortDraft[], closingName: string): UpdateRolloutCohortInput[] {
  return [
    ...cohorts.map((c) => ({
      name: c.name.trim(),
      manualPromotion: c.approval,
      ...(c.kind === 'group' ? { groupToken: c.groupToken } : { percentage: c.percentage }),
    })),
    { name: closingName, percentage: 100 },
  ];
}
