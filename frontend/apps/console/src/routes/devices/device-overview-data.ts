// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect } from 'react';
import { isForbiddenError } from '@/lib/api/errors';
import { useQuery, type QueryState } from '@/lib/hooks/use-query';

// Like the device's Alarms tab, reconcile from the service every 30 seconds.
// Wait for each request to settle before scheduling its next read.
export const OVERVIEW_REFRESH_MS = 30_000;

/** `value` is absent (`data` is null) when the caller may not read it. */
export type OverviewQuery<T> = QueryState<{ value: T } | null>;

export function useOverviewQuery<T>(
  token: string,
  allowed: boolean,
  load: () => Promise<T>,
  refreshMs = 0,
  version = 0,
) {
  const query = useQuery(async () => {
    if (!allowed) return null;
    try {
      const value = await load();
      if (value === undefined) throw new Error('Missing query result');
      return { value };
    } catch (err) {
      if (isForbiddenError(err)) return null;
      throw err;
    }
  }, [version], [token, allowed]);
  const { current, loading, refetch } = query;
  useEffect(() => {
    if (!allowed || !refreshMs || loading || current === null) return;
    const timer = window.setTimeout(refetch, refreshMs);
    return () => window.clearTimeout(timer);
  }, [allowed, current, loading, refreshMs, refetch, token]);
  return query;
}

export function relativeTime(value: string | null | undefined, now: number, locale: string) {
  const time = Date.parse(value ?? '');
  if (!Number.isFinite(time)) return null;
  const seconds = Math.round((time - now) / 1000);
  const magnitude = Math.abs(seconds);
  const formatter = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' });
  if (magnitude >= 86400) return formatter.format(Math.trunc(seconds / 86400), 'day');
  if (magnitude >= 3600) return formatter.format(Math.trunc(seconds / 3600), 'hour');
  if (magnitude >= 60) return formatter.format(Math.trunc(seconds / 60), 'minute');
  return formatter.format(seconds, 'second');
}
