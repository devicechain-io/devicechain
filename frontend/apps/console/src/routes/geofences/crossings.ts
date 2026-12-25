// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n from 'i18next';
import type { GateCrossing } from '@/lib/api/event-processing';

/**
 * Milliseconds since the same device's previous passage the same way, for each of a newest-first
 * list. Null where the list does not hold the earlier passage.
 */
export function sincePrevious(crossings: readonly GateCrossing[]): (number | null)[] {
  const later = new Map<string, number>();
  const out: (number | null)[] = crossings.map(() => null);
  crossings.forEach((c, i) => {
    const key = JSON.stringify([c.deviceToken, c.direction]);
    const next = later.get(key);
    if (next !== undefined) out[next] = Date.parse(crossings[next].crossedAt) - Date.parse(c.crossedAt);
    later.set(key, i);
  });
  return out;
}

const two = (n: number) => String(n).padStart(2, '0');

/** A lap: minutes, seconds and thousandths, with hours only when there are any. */
export function formatLap(ms: number): string {
  const seconds = Math.floor(ms / 1000);
  const minutes = Math.floor(seconds / 60);
  const hours = Math.floor(minutes / 60);
  const head = hours ? `${hours}:${two(minutes % 60)}` : String(minutes);
  return `${head}:${two(seconds % 60)}.${String(ms % 1000).padStart(3, '0')}`;
}

/** An instant to the thousandth of a second, in the console's language and the viewer's time zone. */
export function formatInstant(at: string): string {
  return new Date(at).toLocaleString(i18n.resolvedLanguage ?? 'en', {
    year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit',
    fractionalSecondDigits: 3,
  } as Intl.DateTimeFormatOptions); // fractionalSecondDigits is newer than the TypeScript lib in use
}
