// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n from 'i18next';

type Timestamp = string | Date | null | undefined;

function formatTimestamp(value: Timestamp, fallback: string, dateOnly: boolean): string {
  if (!value) return fallback;
  const date = typeof value === 'string' ? new Date(value) : value;
  if (Number.isNaN(date.getTime())) return fallback;
  // Read on every call so a language switch also changes formatting. Use the
  // resolved catalog language, including when a requested catalog failed to load.
  const locale = i18n.resolvedLanguage ?? 'en';
  return dateOnly ? date.toLocaleDateString(locale) : date.toLocaleString(locale);
}

/** Display a timestamp in the console language and the viewer's local time zone. */
export function formatDateTime(value: Timestamp, fallback = '—'): string {
  return formatTimestamp(value, fallback, false);
}

/** Preserve date-only displays while using the same console language. */
export function formatDate(value: Timestamp): string {
  return formatTimestamp(value, '—', true);
}

/** Display a number in the same language as the surrounding console text. */
export function formatNumber(value: number | string, maximumFractionDigits?: number): string {
  const locale = i18n.resolvedLanguage ?? 'en';
  const n = Number(value);
  if (typeof value === 'string' && (!value.trim() || !Number.isFinite(n))) return value;
  if (maximumFractionDigits === undefined) return n.toLocaleString(locale);
  // Keep small non-zero readings visible within the same decimal-place budget.
  const magnitude = Math.abs(n);
  return n.toLocaleString(locale, {
    maximumFractionDigits,
    notation: magnitude > 0 && magnitude < 10 ** -maximumFractionDigits ? 'scientific' : 'standard',
  });
}

/** Every digit of the value, for a limit someone approves: 0.0004 is never shown as 0. */
export function formatExactNumber(value: number): string {
  return value.toLocaleString(i18n.resolvedLanguage ?? 'en', { maximumSignificantDigits: 17 });
}

const DURATION_UNITS: [Intl.NumberFormatOptions['unit'], number][] = [
  ['day', 86400], ['hour', 3600], ['minute', 60], ['second', 1],
];

/** A span of whole seconds in plain units (86400 is "1 day"), at most `most` of them; '' when not a positive whole number. For a limit someone approves, ask for all four. */
export function formatDuration(seconds: number, most = 3): string {
  if (!Number.isSafeInteger(seconds) || seconds <= 0) return '';
  const locale = i18n.resolvedLanguage ?? 'en';
  let rest = seconds;
  const parts: string[] = [];
  for (const [unit, size] of DURATION_UNITS) {
    const count = Math.floor(rest / size);
    rest -= count * size;
    if (count > 0 && parts.length < most) {
      parts.push(new Intl.NumberFormat(locale, { style: 'unit', unit, unitDisplay: 'long' }).format(count));
    }
  }
  return parts.join(' ');
}
