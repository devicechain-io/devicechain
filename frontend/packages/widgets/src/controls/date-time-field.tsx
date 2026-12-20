// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId, useLayoutEffect, useRef, useState, type ComponentPropsWithRef, type KeyboardEvent } from 'react';

import { Button, colors, TextField } from './base';
import { popupStyle } from './popup';

const datePattern = /^\d{4}-\d{2}-\d{2}$/;
const pad = (number: number) => String(number).padStart(2, '0');

function dayKey(date: Date) {
  return `${String(date.getUTCFullYear()).padStart(4, '0')}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())}`;
}

function day(value: string) {
  return new Date(`${value}T12:00:00Z`);
}

function validDay(value: string) {
  const date = day(value);
  return datePattern.test(value) && Number.isFinite(date.getTime()) && dayKey(date) === value;
}

// Validate the civil fields without normalizing them through a timezone. The caller still
// owns the conversion to instants, including the browser's treatment of a DST gap or fold.
export function validDateTime(value: string) {
  const [date, time = ''] = value.split('T');
  return validDay(date) && /^(?:[01]\d|2[0-3]):[0-5]\d$/.test(time);
}

function move(date: Date, days: number) {
  const next = new Date(date);
  next.setUTCDate(next.getUTCDate() + days);
  return next;
}

function month(date: Date, months: number) {
  const next = new Date(date);
  next.setUTCDate(1);
  next.setUTCMonth(next.getUTCMonth() + months + 1, 0);
  next.setUTCDate(Math.min(next.getUTCDate(), date.getUTCDate()));
  return next;
}

function words(locale?: string) {
  switch (locale?.split('-')[0].toLowerCase()) {
    case 'es': return { calendar: 'Abrir calendario', previous: 'Mes anterior', next: 'Mes siguiente', clear: 'Borrar' };
    case 'de': return { calendar: 'Kalender öffnen', previous: 'Vorheriger Monat', next: 'Nächster Monat', clear: 'Löschen' };
    case 'zh': return { calendar: '打开日历', previous: '上个月', next: '下个月', clear: '清除' };
    default: return { calendar: 'Open calendar', previous: 'Previous month', next: 'Next month', clear: 'Clear' };
  }
}

function civilInput(text: string, locale: string | undefined, format: Intl.DateTimeFormat) {
  const normalized = Array.from({ length: 10 }, (_, n) => new Intl.NumberFormat(locale).format(n))
    .reduce((raw, digit, n) => raw.split(digit).join(String(n)), text.trim()).replace(/[\u061c\u200e\u200f]/g, '');
  const parts = /^(\d{4}-\d{2}-\d{2})[T\s]+(.*)$/.exec(normalized);
  if (!parts) return normalized;
  const [, date, time] = parts;
  if (/^(?:[01]\d|2[0-3]):[0-5]\d$/.test(time)) return `${date}T${time}`;

  // Intl supplies localized day periods (including those that precede the time).
  const periods = [0, 12].map((hour) =>
    format.formatToParts(Date.UTC(2000, 0, 1, hour)).find((part) => part.type === 'dayPeriod')?.value);
  const clock = /(\d{1,2})\D(\d{2})/.exec(time);
  if (!clock) return normalized;
  const residue = time.replace(clock[0], '').trim().toLocaleLowerCase(locale);
  let hour = Number(clock[1]);
  const minute = Number(clock[2]);
  if (residue) {
    const half = periods.findIndex((period) => period?.toLocaleLowerCase(locale) === residue);
    if (half < 0 || hour < 1 || hour > 12) return normalized;
    hour = (hour % 12) + half * 12;
  } else if (hour > 23) {
    const cycle = (format.resolvedOptions() as Intl.ResolvedDateTimeFormatOptions & { hourCycle?: string }).hourCycle;
    if (hour !== 24 || cycle !== 'h24') return normalized;
    hour = 0;
  }
  return minute < 60 ? `${date}T${pad(hour)}:${pad(minute)}` : normalized;
}

function firstDay(locale?: string) {
  // Older Safari exposes weekInfo as an accessor. Both surfaces use ISO weekday numbers.
  const region = new Intl.Locale(locale ?? new Intl.DateTimeFormat().resolvedOptions().locale) as Intl.Locale & {
    getWeekInfo?: () => { firstDay: number };
    weekInfo?: { firstDay: number };
  };
  return (region.getWeekInfo?.()?.firstDay ?? region.weekInfo?.firstDay ?? (region.maximize().region === 'US' ? 7 : 1)) % 7;
}

export function DateTimeField({
  value, max, min, locale, onValueChange, style, ...props
}: Omit<ComponentPropsWithRef<'input'>, 'onChange' | 'value' | 'ref'> & {
  value: string;
  onValueChange: (value: string) => void;
  locale?: string;
  min?: string;
  max?: string;
}) {
  const id = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<string | null>(null);
  const labels = words(locale);
  const display = new Intl.DateTimeFormat(locale, { timeStyle: 'short', timeZone: 'UTC' });
  const selected = value.slice(0, 10);
  const time = value.split('T')[1];
  // One form in every locale: a two-digit 24-hour time. Typing 7:00, 07:00 or 7:00 AM is accepted.
  const formatted = validDateTime(value) ? `${selected} ${time}` : value;
  const hint = 'YYYY-MM-DD HH:MM';
  const close = () => { setOpen(false); trigger.current?.focus(); };

  return <div style={{ display: 'flex', flexDirection: 'column', gap: 3, minWidth: 0 }}>
    <div style={{ display: 'flex', alignItems: 'stretch', gap: 5 }}>
      <TextField {...props} value={draft ?? formatted} autoComplete="off" spellCheck={false}
        placeholder={hint} aria-describedby={id}
        onBlur={() => setDraft(null)}
        onChange={(event) => {
          setDraft(event.target.value);
          onValueChange(civilInput(event.target.value, locale, display));
        }}
        style={{ flex: '1 1 0', width: '100%', ...style }} />
      <Button ref={trigger} aria-label={labels.calendar} aria-haspopup="dialog" aria-expanded={open}
        aria-controls={open ? `${id}-calendar` : undefined} onClick={() => setOpen(!open)} style={{ paddingInline: 8 }}>
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" aria-hidden="true">
          <rect x="3" y="5" width="18" height="16" rx="2" /><path d="M3 10h18M8 3v4M16 3v4M8 15h2m4 0h2" />
        </svg>
      </Button>
      {value && <Button aria-label={labels.clear} style={{ paddingInline: 8 }} onClick={() => {
        setDraft(null);
        onValueChange('');
        const field = trigger.current?.getRootNode() as Document | ShadowRoot | undefined;
        if (field && props.id) field.getElementById(props.id)?.focus();
      }}>×</Button>}
    </div>
    <span id={id} style={{ color: colors.muted, fontSize: '0.88em' }}>
      {hint}
    </span>
    {open && trigger.current && <Calendar anchor={trigger.current} id={`${id}-calendar`} labels={labels} locale={locale}
      value={selected} min={min?.slice(0, 10)} max={max?.slice(0, 10)} close={close}
      choose={(day) => { onValueChange(`${day}T${validDateTime(value) ? time : '00:00'}`); close(); }} />}
  </div>;
}

function Calendar({ anchor, id, labels, locale, value, min, max, choose, close }: {
  anchor: HTMLButtonElement;
  id: string;
  labels: ReturnType<typeof words>;
  locale?: string;
  value: string;
  min?: string;
  max?: string;
  choose: (date: string) => void;
  close: () => void;
}) {
  const [focus, setFocus] = useState(() => {
    if (validDay(value)) return day(value);
    const now = new Date();
    return day(`${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`);
  });
  const panel = useRef<HTMLDivElement>(null);
  const dayRef = useRef<HTMLButtonElement>(null);
  const weekStart = firstDay(locale);
  const label = new Intl.DateTimeFormat(locale, { month: 'long', year: 'numeric', timeZone: 'UTC' });
  const long = new Intl.DateTimeFormat(locale, { dateStyle: 'full', timeZone: 'UTC' });
  const short = new Intl.DateTimeFormat(locale, { weekday: 'short', timeZone: 'UTC' });
  const number = new Intl.NumberFormat(locale);
  const first = move(focus, 1 - focus.getUTCDate());
  const start = move(first, -((first.getUTCDay() - weekStart + 7) % 7));
  const focusKey = dayKey(focus);

  useLayoutEffect(() => { dayRef.current?.focus({ preventScroll: true }); }, [focus]);
  useLayoutEffect(() => {
    const root = anchor.getRootNode();
    const outside = (event: Event) => {
      if (panel.current && !event.composedPath().includes(panel.current) && !event.composedPath().includes(anchor)) close();
    };
    root.addEventListener('pointerdown', outside);
    return () => root.removeEventListener('pointerdown', outside);
  }, [anchor, close]);

  function keys(event: KeyboardEvent) {
    const weekday = (focus.getUTCDay() - weekStart + 7) % 7;
    let next: Date;
    switch (event.key) {
      case 'ArrowLeft': next = move(focus, -1); break;
      case 'ArrowRight': next = move(focus, 1); break;
      case 'ArrowUp': next = move(focus, -7); break;
      case 'ArrowDown': next = move(focus, 7); break;
      case 'Home': next = move(focus, -weekday); break;
      case 'End': next = move(focus, 6 - weekday); break;
      case 'PageUp': next = month(focus, event.shiftKey ? -12 : -1); break;
      case 'PageDown': next = month(focus, event.shiftKey ? 12 : 1); break;
      default: return;
    }
    event.preventDefault();
    setFocus(next);
  }

  return <div ref={panel} style={{ ...popupStyle, padding: 8, width: '100%', marginBlock: 4, fontSize: 13 }}>
    <div role="dialog" id={id} aria-labelledby={`${id}-month`} onKeyDown={(event) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        close();
      }
    }} onBlur={(event) => {
      const next = event.relatedTarget;
      if (next && next !== anchor && !event.currentTarget.contains(next)) close();
    }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 4 }}>
        <Button aria-label={labels.previous} onClick={() => setFocus(month(focus, -1))}>‹</Button>
        <strong id={`${id}-month`} aria-live="polite">{label.format(focus)}</strong>
        <Button aria-label={labels.next} onClick={() => setFocus(month(focus, 1))}>›</Button>
      </div>
      <table role="grid" aria-labelledby={`${id}-month`} onKeyDown={keys} style={{ tableLayout: 'fixed', width: '100%', textAlign: 'center' }}>
        <thead><tr>{Array.from({ length: 7 }, (_, index) => <th key={index} scope="col" style={{ fontSize: 11 }}>
          {short.format(move(start, index))}
        </th>)}</tr></thead>
        <tbody>{Array.from({ length: 6 }, (_, week) => <tr key={week}>
          {Array.from({ length: 7 }, (_, index) => {
            const date = move(start, week * 7 + index);
            const key = dayKey(date);
            const unavailable = Boolean((min && key < min) || (max && key > max));
            return <td key={key} aria-selected={value === key}>
              <Button ref={key === focusKey ? dayRef : undefined} tabIndex={key === focusKey ? 0 : -1}
                aria-label={long.format(date)} aria-disabled={unavailable || undefined}
                onClick={() => { if (!unavailable) choose(key); }}
                style={{
                  width: '100%', minHeight: 32, padding: 0, border: 0,
                  color: value === key ? colors.primaryForeground : date.getUTCMonth() === focus.getUTCMonth() ? colors.foreground : colors.muted,
                  background: value === key ? colors.primary : 'transparent', opacity: unavailable ? 0.4 : undefined,
                }}>{number.format(date.getUTCDate())}</Button>
            </td>;
          })}
        </tr>)}</tbody>
      </table>
    </div>
  </div>;
}
