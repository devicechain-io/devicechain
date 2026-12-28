// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The schedules the form can show, and the cron expression each one is saved as. An expression it
// cannot show is kept as it is, under 'custom'.

export type Repeat = 'daily' | 'weekly' | 'monthly' | 'custom';

export interface Schedule {
  repeat: Repeat;
  /** HH:mm, read in the report's time zone. */
  time: string;
  /** 0 is Sunday. */
  weekdays: number[];
  dayOfMonth: number;
  /** The expression itself, for a custom schedule. */
  cron: string;
}

export const DEFAULT_SCHEDULE: Schedule = { repeat: 'weekly', time: '07:00', weekdays: [1], dayOfMonth: 1, cron: '' };

/** The days of readings that fit a schedule: a report then covers the time since the last one. */
export const WINDOW_FOR: Record<Exclude<Repeat, 'custom'>, number> = { daily: 1, weekly: 7, monthly: 31 };

const two = (n: number) => String(n).padStart(2, '0');

function whole(text: string, min: number, max: number): number | null {
  if (!/^\d{1,2}$/.test(text)) return null;
  const n = Number(text);
  return n >= min && n <= max ? n : null;
}

/** The weekdays of a list such as "1-5" or "1,3,7", or null if it is anything else. */
function weekdaysOf(field: string): number[] | null {
  const days = new Set<number>();
  for (const part of field.split(',')) {
    const ends = part.split('-').map((end) => whole(end, 0, 7));
    const [from, to = from] = ends;
    if (ends.length > 2 || from == null || to == null || from > to) return null;
    for (let day = from; day <= to; day++) days.add(day % 7);
  }
  return [...days].sort((a, b) => a - b);
}

export function scheduleOf(cron: string): Schedule {
  const custom: Schedule = { ...DEFAULT_SCHEDULE, repeat: 'custom', cron };
  const fields = cron.trim().split(/\s+/);
  if (fields.length !== 5) return custom;
  const [minuteField, hourField, dayField, month, weekdayField] = fields;
  const minute = whole(minuteField, 0, 59);
  const hour = whole(hourField, 0, 23);
  if (minute === null || hour === null || month !== '*') return custom;
  const at = { ...custom, time: `${two(hour)}:${two(minute)}` };
  if (dayField === '*' && weekdayField === '*') return { ...at, repeat: 'daily' };
  if (dayField === '*') {
    const weekdays = weekdaysOf(weekdayField);
    return weekdays ? { ...at, repeat: 'weekly', weekdays } : custom;
  }
  const dayOfMonth = weekdayField === '*' ? whole(dayField, 1, 31) : null;
  return dayOfMonth === null ? custom : { ...at, repeat: 'monthly', dayOfMonth };
}

/** The expression to save, or null while the schedule is incomplete. */
export function cronOf(schedule: Schedule): string | null {
  if (schedule.repeat === 'custom') return schedule.cron.trim() || null;
  const [hour, minute] = schedule.time.split(':').map((part) => whole(part, 0, 59));
  if (hour == null || minute == null) return null;
  const at = `${minute} ${hour}`;
  if (schedule.repeat === 'daily') return `${at} * * *`;
  if (schedule.repeat === 'monthly') return `${at} ${schedule.dayOfMonth} * *`;
  if (schedule.weekdays.length === 0) return null;
  return `${at} * * ${[...schedule.weekdays].sort((a, b) => a - b).join(',')}`;
}

/** The name of a weekday, where 0 is Sunday. */
export function weekdayName(day: number, language: string, style: 'long' | 'short' = 'long'): string {
  // 4 January 1970 was a Sunday.
  return new Intl.DateTimeFormat(language, { weekday: style, timeZone: 'UTC' }).format(new Date(Date.UTC(1970, 0, 4 + day)));
}
