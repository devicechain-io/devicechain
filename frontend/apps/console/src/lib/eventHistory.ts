// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The filters of the event-history view, turned into one events search. Pure, so the rules
// that decide what is asked of the server are tested without rendering anything.
import type { EventSearchOptions } from '@/lib/api/event-management';

export const EVENT_HISTORY_PAGE_SIZE = 25;

export type RangeKey = '1h' | '24h' | '7d' | '30d' | 'all' | 'custom';

// Preset ranges, in hours back from the moment the range was chosen.
export const RANGE_HOURS: Readonly<Record<Exclude<RangeKey, 'all' | 'custom'>, number>> = {
  '1h': 1,
  '24h': 24,
  '7d': 24 * 7,
  '30d': 24 * 30,
};

export const RANGE_KEYS: readonly RangeKey[] = ['1h', '24h', '7d', '30d', 'all', 'custom'];

// The entity classes an event can be recorded against, other than the device itself (which
// has its own filter).
export const ANCHOR_TYPES = ['asset', 'area', 'customer', 'group'] as const;
export type AnchorType = (typeof ANCHOR_TYPES)[number];

// The event types the API names, as their ordinals.
export const EVENT_TYPES: readonly number[] = [0, 1, 2, 3, 4, 5, 6];

export interface EventHistoryFilters {
  deviceToken?: string;
  range: RangeKey;
  // The instant the range was chosen (or last refreshed). Every page of one search is read
  // up to this instant, so events arriving while someone pages do not shift the pages.
  now: Date;
  // datetime-local values ("2026-12-01T09:30"), in the viewer's time zone. Custom range only.
  from: string;
  to: string;
  eventTypes: number[];
  anchorType: AnchorType | '';
  anchorToken: string;
}

export type RangeProblem = 'inverted' | 'invalid';

export type EventSearchPlan =
  | { search: Omit<EventSearchOptions, 'pageNumber' | 'pageSize'>; problem?: undefined }
  | { search?: undefined; problem: RangeProblem };

// A datetime-local value names a minute. As the START of a range it means that minute's first
// instant; as the END it means its last, so "to 10:30" includes an event at 10:30:45.
function localInstant(value: string, end: boolean): Date | null {
  if (!value) return null;
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return null;
  // A value with seconds (a browser may offer them) is already precise to the second.
  const precision = /T\d{2}:\d{2}$/.test(value) ? 60_000 : 1_000;
  return end ? new Date(d.getTime() + precision - 1) : d;
}

/** The search the filters ask for, or why they cannot be asked. Paging is added by the caller. */
export function planEventSearch(f: EventHistoryFilters): EventSearchPlan {
  let startTime: string | undefined;
  let endTime: string | undefined;
  if (f.range === 'custom') {
    const start = localInstant(f.from, false);
    const end = localInstant(f.to, true);
    if ((f.from && !start) || (f.to && !end)) return { problem: 'invalid' };
    if (start && end && start.getTime() > end.getTime()) return { problem: 'inverted' };
    startTime = start?.toISOString();
    endTime = end?.toISOString();
  } else {
    endTime = f.now.toISOString();
    if (f.range !== 'all') {
      startTime = new Date(f.now.getTime() - RANGE_HOURS[f.range] * 3_600_000).toISOString();
    }
  }
  const token = f.anchorToken.trim();
  return {
    search: {
      deviceToken: f.deviceToken || undefined,
      eventTypes: f.eventTypes.length > 0 ? [...f.eventTypes].sort((a, b) => a - b) : undefined,
      startTime,
      endTime,
      // Half an anchor (a type with no token) is no filter yet, not a filter on nothing.
      anchor: f.anchorType && token ? { type: f.anchorType, token } : undefined,
    },
  };
}

/** Whether any filter narrows the history, beyond the time range. */
export function narrowsBeyondTime(f: EventHistoryFilters): boolean {
  return f.eventTypes.length > 0 || (!!f.anchorType && f.anchorToken.trim() !== '');
}
