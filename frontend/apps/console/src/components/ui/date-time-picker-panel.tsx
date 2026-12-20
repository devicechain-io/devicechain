// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type Ref } from 'react';
import { ChevronLeft, ChevronRight, ChevronsLeft, ChevronsRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Button } from './button';
import { IconButton } from './icon-button';
import { SelectContent, SelectItem, SelectRoot, SelectTrigger, SelectValue } from './select';
import { calendarDate, inDateTimeRange, isDateTimeValue, type DateTimeKind } from './date-time-value';

function today() {
  const date = new Date();
  return `${date.getFullYear()}-${twoDigits(date.getMonth() + 1)}-${twoDigits(date.getDate())}`;
}

const twoDigits = (value: number) => String(value).padStart(2, '0');

function shiftDays(day: Date, amount: number) {
  const shifted = new Date(day);
  shifted.setUTCDate(day.getUTCDate() + amount);
  return shifted;
}

function shiftMonths(day: Date, amount: number) {
  const shifted = new Date(day);
  shifted.setUTCDate(1);
  shifted.setUTCMonth(day.getUTCMonth() + amount + 1, 0);
  shifted.setUTCDate(Math.min(day.getUTCDate(), shifted.getUTCDate()));
  return shifted;
}

function firstWeekday(locale: string) {
  // Older Intl implementations expose weekInfo as a getter. The fallback covers
  // the console's shipped locales on browsers predating both versions.
  const loc = new Intl.Locale(locale) as Intl.Locale & {
    getWeekInfo?: () => { firstDay: number };
    weekInfo?: { firstDay: number };
  };
  const first = loc.getWeekInfo?.().firstDay ?? loc.weekInfo?.firstDay;
  return first === undefined ? (loc.maximize().region === 'US' ? 0 : 1) : first % 7;
}

interface PanelProps {
  kind: DateTimeKind;
  locale: string;
  value: string;
  min?: string;
  max?: string;
  onSelect: (value: string) => void;
  onCancel: () => void;
}

export default function PickerPanel({ kind, locale, value, min, max, onSelect, onCancel }: PanelProps) {
  const { t } = useTranslation('common');
  const hasDate = kind !== 'time';
  const hasTime = kind !== 'date';
  const selected = isDateTimeValue(value, kind) ? value : '';
  const first = calendarDate(hasDate && min ? min.slice(0, 10) : '0001-01-01');
  const last = calendarDate(hasDate && max ? max.slice(0, 10) : '9999-12-31');
  const clampDay = (day: Date) => day < first ? first : day > last ? last : day;
  const initialDay = clampDay(calendarDate((hasDate && selected.slice(0, 10)) || today()));
  const [active, setActive] = useState(initialDay);
  const chosenDay = selected ? selected.slice(0, 10) : '';
  const [day, setDay] = useState(kind === 'datetime' ? initialDay.toISOString().slice(0, 10) : chosenDay);
  const initialTime = (kind === 'datetime' ? selected.slice(11) : selected) || '00:00';
  const [time, setTime] = useState(initialTime);
  const next = kind === 'datetime' ? `${day}T${time}` : time;
  const canApply = inDateTimeRange(next, min, max);
  const initiallyFocused = useRef<HTMLButtonElement>(null);
  const focusDay = useRef(hasDate);
  const dayButton = useRef<HTMLButtonElement>(null);
  const monthId = useId();
  const keyboardId = useId();

  useLayoutEffect(() => {
    if (focusDay.current) {
      dayButton.current?.focus();
      focusDay.current = false;
    }
  }, [active]);
  useLayoutEffect(() => {
    initiallyFocused.current?.focus();
  }, []);

  const weekStart = firstWeekday(locale);
  const weekIndex = (date: Date) => (date.getUTCDay() - weekStart + 7) % 7;
  const month = new Date(active);
  month.setUTCDate(1);
  const lastOfMonth = shiftDays(shiftMonths(month, 1), -1);
  const weeks = Math.ceil((weekIndex(month) + lastOfMonth.getUTCDate()) / 7);
  const gridStart = shiftDays(month, -weekIndex(month));
  const monthLabel = new Intl.DateTimeFormat(locale, { month: 'long', year: 'numeric', timeZone: 'UTC' });
  const weekdayLabel = new Intl.DateTimeFormat(locale, { weekday: 'long', timeZone: 'UTC' });
  const weekdayShort = new Intl.DateTimeFormat(locale, { weekday: 'short', timeZone: 'UTC' });
  const dayLabel = new Intl.DateTimeFormat(locale, { dateStyle: 'full', timeZone: 'UTC' });
  const todayValue = today();
  const sameMonth = (a: Date, b: Date) => a.getUTCMonth() === b.getUTCMonth() && a.getUTCFullYear() === b.getUTCFullYear();

  function moveFocus(event: KeyboardEvent<HTMLTableElement>) {
    let target: Date;
    switch (event.key) {
      case 'ArrowLeft': target = shiftDays(active, -1); break;
      case 'ArrowRight': target = shiftDays(active, 1); break;
      case 'ArrowUp': target = shiftDays(active, -7); break;
      case 'ArrowDown': target = shiftDays(active, 7); break;
      case 'Home': target = shiftDays(active, -weekIndex(active)); break;
      case 'End': target = shiftDays(active, 6 - weekIndex(active)); break;
      case 'PageUp': target = shiftMonths(active, event.shiftKey ? -12 : -1); break;
      case 'PageDown': target = shiftMonths(active, event.shiftKey ? 12 : 1); break;
      default: return;
    }
    event.preventDefault();
    const bounded = clampDay(target);
    if (+bounded === +active) return;
    focusDay.current = true;
    setActive(bounded);
  }

  const nav = (offset: number, label: string, Icon: typeof ChevronLeft) => {
    const target = clampDay(shiftMonths(active, offset));
    const blocked = sameMonth(target, active);
    return (
      <IconButton label={label} size="md" tooltip={false} aria-disabled={blocked || undefined}
        className="aria-disabled:opacity-40" onClick={() => { if (!blocked) setActive(target); }}>
        <Icon className="size-4" />
      </IconButton>
    );
  };

  return (
    <div data-slot="date-time-picker-panel" className="space-y-3">
      {hasDate && (
        <>
          <div className="flex items-center justify-between gap-1">
            <div className="flex">
              {nav(-12, t('dateTimePreviousYear'), ChevronsLeft)}
              {nav(-1, t('dateTimePreviousMonth'), ChevronLeft)}
            </div>
            <h2 id={monthId} aria-live="polite" className="text-center text-sm font-semibold">{monthLabel.format(month)}</h2>
            <div className="flex">
              {nav(1, t('dateTimeNextMonth'), ChevronRight)}
              {nav(12, t('dateTimeNextYear'), ChevronsRight)}
            </div>
          </div>
          <span id={keyboardId} className="sr-only">{t('dateTimeCalendarKeys')}</span>
          <table role="grid" aria-labelledby={monthId} aria-describedby={keyboardId}
            className="w-full table-fixed border-separate border-spacing-y-0.5 text-center" onKeyDown={moveFocus}>
            <thead>
              <tr>{Array.from({ length: 7 }, (_, column) => {
                const date = shiftDays(gridStart, column);
                return <th key={column} scope="col" abbr={weekdayLabel.format(date)}
                  className="pb-1 text-xs font-medium text-muted-foreground">{weekdayShort.format(date)}</th>;
              })}</tr>
            </thead>
            <tbody>
              {Array.from({ length: weeks }, (_, row) => (
                <tr key={row}>
                  {Array.from({ length: 7 }, (_, column) => {
                    const date = shiftDays(gridStart, row * 7 + column);
                    if (!sameMonth(date, month)) return <td key={column} className="h-8" />;
                    const iso = date.toISOString().slice(0, 10);
                    const isActive = +date === +active;
                    const isSelected = day === iso;
                    return (
                      <td key={column} aria-selected={isSelected}>
                        <Button type="button" variant={isSelected ? 'default' : 'ghost'}
                          className={cn('h-8 w-full px-0 tabular-nums', iso === todayValue && !isSelected && 'border border-input font-semibold')}
                          ref={isActive ? dayButton : undefined}
                          tabIndex={isActive ? 0 : -1}
                          aria-label={dayLabel.format(date)}
                          aria-current={iso === todayValue ? 'date' : undefined}
                          disabled={date < first || date > last}
                          onClick={() => {
                            if (kind === 'date') onSelect(iso);
                            else { setDay(iso); setActive(date); }
                          }}>
                          {date.getUTCDate()}
                        </Button>
                      </td>
                    );
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
      {hasTime && <TimeOptions locale={locale} time={time} onChange={setTime} focusRef={hasDate ? undefined : initiallyFocused} />}
      {hasTime && !canApply && <p role="status" className="text-xs text-destructive">{t('dateTimeOutOfRange')}</p>}
      <div className="flex justify-end gap-2 border-t border-border pt-2">
        <Button type="button" variant="ghost" size="sm" onClick={onCancel}>{t('cancel')}</Button>
        {hasTime && <Button type="button" size="sm" disabled={!canApply} onClick={() => onSelect(next)}>{t('dateTimeApply')}</Button>}
      </div>
    </div>
  );
}

function TimeOptions({ locale, time, onChange, focusRef }: {
  locale: string; time: string; onChange: (value: string) => void; focusRef?: Ref<HTMLButtonElement>;
}) {
  const { t } = useTranslation('common');
  const [hour, minute, second] = time.split(':');
  const formatter = new Intl.DateTimeFormat(locale, { hour: 'numeric', timeZone: 'UTC' });
  const formatHour = (value: string) => formatter.format(new Date(`2000-01-01T${value}:00Z`));
  const hourId = useId();
  const minuteId = useId();
  const suffix = second ? `:${second}` : '';
  return (
    <div className="grid grid-cols-2 gap-2">
      <div>
        <label htmlFor={hourId} className="mb-1 block text-xs font-medium">{t('dateTimeHour')}</label>
        <SelectRoot value={hour} onValueChange={value => onChange(`${value}:${minute}${suffix}`)}>
          <SelectTrigger id={hourId} ref={focusRef}><SelectValue /></SelectTrigger>
          <SelectContent>{Array.from({ length: 24 }, (_, i) => {
            const value = twoDigits(i);
            return <SelectItem key={value} value={value}>{formatHour(value)}</SelectItem>;
          })}</SelectContent>
        </SelectRoot>
      </div>
      <div>
        <label htmlFor={minuteId} className="mb-1 block text-xs font-medium">{t('dateTimeMinute')}</label>
        <SelectRoot value={minute} onValueChange={value => onChange(`${hour}:${value}${suffix}`)}>
          <SelectTrigger id={minuteId}><SelectValue /></SelectTrigger>
          <SelectContent>{Array.from({ length: 60 }, (_, i) => {
            const value = twoDigits(i);
            return <SelectItem key={value} value={value}>{value}</SelectItem>;
          })}</SelectContent>
        </SelectRoot>
      </div>
    </div>
  );
}
