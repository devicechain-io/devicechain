// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

export type DateTimeKind = 'date' | 'datetime' | 'time';

const DATE = /^\d{4}-\d{2}-\d{2}$/;
const TIME = /^(?:[01]\d|2[0-3]):[0-5]\d(?::[0-5]\d)?$/;
const EXAMPLE = '2006-11-23T16:45:30';

// UTC is only a coordinate system for Gregorian calendar math and formatting.
// The string returned to the caller has no offset and can even name a DST gap.
export function calendarDate(date: string): Date {
  return new Date(`${date}T00:00:00Z`);
}

function validDate(date: string): boolean {
  if (!DATE.test(date) || date.startsWith('0000')) return false;
  const day = calendarDate(date);
  return Number.isFinite(+day) && day.toISOString().slice(0, 10) === date;
}

export function isDateTimeValue(value: string, kind: DateTimeKind): boolean {
  if (kind === 'time') return TIME.test(value);
  if (kind === 'date') return validDate(value);
  return value[10] === 'T' && validDate(value.slice(0, 10)) && TIME.test(value.slice(11));
}

export function inDateTimeRange(value: string, min?: string, max?: string): boolean {
  // Compare equivalent minute and second spellings as equal.
  const seconds = (v: string) => /\d\d:\d\d$/.test(v) && !/\d\d:\d\d:\d\d$/.test(v) ? `${v}:00` : v;
  if (min && max && TIME.test(value) && seconds(min) > seconds(max)) {
    return seconds(value) >= seconds(min) || seconds(value) <= seconds(max);
  }
  return (!min || seconds(value) >= seconds(min)) && (!max || seconds(value) <= seconds(max));
}

export function dateTimeFormatter(locale: string, kind: DateTimeKind, seconds = false) {
  return new Intl.DateTimeFormat(locale, {
    calendar: 'gregory', timeZone: 'UTC', numberingSystem: 'latn',
    ...(kind !== 'time' && { year: 'numeric', month: '2-digit', day: '2-digit' }),
    ...(kind !== 'date' && { hour: 'numeric', minute: '2-digit', ...(seconds && { second: '2-digit' }) }),
  });
}

function formatDate(value: string, kind: DateTimeKind): Date {
  if (kind === 'date') return calendarDate(value);
  return new Date(`${kind === 'time' ? `2000-01-01T${value}` : value}Z`);
}

export function formatDateTime(value: string, kind: DateTimeKind, locale: string): string {
  if (!isDateTimeValue(value, kind)) return value;
  return dateTimeFormatter(locale, kind, /:\d{2}:\d{2}$/.test(value)).format(formatDate(value, kind));
}

export function dateTimeExample(kind: DateTimeKind, locale: string): string {
  const value = kind === 'date' ? EXAMPLE.slice(0, 10) : kind === 'time' ? EXAMPLE.slice(11, 16) : EXAMPLE.slice(0, 16);
  return formatDateTime(value, kind, locale);
}

function normalize(text: string): string {
  return text.normalize('NFKC').replace(/[\u200e\u200f\u061c]/g, '').toLowerCase();
}

function literal(text: string): string {
  return normalize(text).replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/\s+/g, '\\s*');
}

function parseLocalized(text: string, kind: DateTimeKind, locale: string, seconds: boolean): string | null {
  const formatter = dateTimeFormatter(locale, kind, seconds);
  const parts = formatter.formatToParts(new Date(`${EXAMPLE}Z`));
  const period = (hour: string) => formatter.formatToParts(new Date(`2006-11-23T${hour}:00:00Z`))
    .find(part => part.type === 'dayPeriod')?.value ?? '';
  const am = period('04');
  const pm = period('16');
  const pattern = parts.map(({ type, value }) => {
    if (type === 'literal') return literal(value);
    if (type === 'dayPeriod') return `(?<dayPeriod>${literal(am)}|${literal(pm)})`;
    return type === 'year' ? '(?<year>\\d{4})' : `(?<${type}>\\d{1,2})`;
  }).join('');
  const groups = new RegExp(`^${pattern}$`).exec(text)?.groups;
  if (!groups) return null;

  const pad = (s: string) => s.padStart(2, '0');
  const date = `${groups.year}-${pad(groups.month ?? '')}-${pad(groups.day ?? '')}`;
  if (kind === 'date') return date;
  let hour = Number(groups.hour);
  if (groups.dayPeriod) {
    if (hour < 1 || hour > 12) return null;
    hour = hour % 12 + (normalize(groups.dayPeriod) === normalize(pm) ? 12 : 0);
  } else if (hour === 24 && formatter.formatToParts(new Date('2006-11-23T00:00:00Z'))
    .some(part => part.type === 'hour' && part.value === '24')) {
    hour = 0;
  }
  const time = `${pad(String(hour))}:${pad(groups.minute)}${seconds ? `:${pad(groups.second)}` : ''}`;
  return kind === 'time' ? time : `${date}T${time}`;
}

/** Parse localized text or an ISO wall-clock spelling, without resolving a time zone. */
export function parseDateTime(text: string, kind: DateTimeKind, locale: string): string | null {
  const value = normalize(text.trim());
  if (!value) return '';
  const iso = kind === 'datetime' ? value.replace(/[t ]/, 'T') : value;
  if (isDateTimeValue(iso, kind)) return iso;
  const parsed = parseLocalized(value, kind, locale, false)
    ?? (kind !== 'date' ? parseLocalized(value, kind, locale, true) : null);
  return parsed && isDateTimeValue(parsed, kind) ? parsed : null;
}
