// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Suspense, useId, useLayoutEffect, useRef, useState, type ComponentProps } from 'react';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { CalendarDays, Clock, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { IconButton } from './icon-button';
import { Input } from './input';
import { Popover, PopoverAnchor, PopoverContent, PopoverTrigger } from './popover';
import { dateTimeExample, formatDateTime, inDateTimeRange, isDateTimeValue, parseDateTime, type DateTimeKind } from './date-time-value';

const PickerPanel = lazy(() => import('./date-time-picker-panel'));

type FieldProps = Pick<ComponentProps<typeof Input>,
  'id' | 'disabled' | 'required' | 'className' | 'aria-label' | 'aria-labelledby' | 'aria-describedby' | 'aria-invalid'
> & {
  /** A date (YYYY-MM-DD), a wall-clock date and time (YYYY-MM-DDTHH:mm), or a time (HH:mm). */
  value: string;
  onChange: (value: string) => void;
  min?: string;
  max?: string;
  /** For submissions outside a form. Incomplete text stays visible and never overwrites the stored value. */
  onInvalidChange?: (invalid: boolean) => void;
};

export function DatePicker(props: FieldProps) {
  return <DateTimeField {...props} kind="date" />;
}

export function DateTimePicker(props: FieldProps) {
  return <DateTimeField {...props} kind="datetime" />;
}

export function TimeField(props: FieldProps) {
  return <DateTimeField {...props} kind="time" />;
}

function DateTimeField({
  kind, value, onChange, onInvalidChange, min, max, disabled, required, className,
  'aria-describedby': describedBy, 'aria-invalid': externalInvalid, ...props
}: FieldProps & { kind: DateTimeKind }) {
  const { t, i18n } = useTranslation('common');
  const locale = i18n.language || 'en';
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<{ text: string; value: string; locale: string; problem?: 'format' | 'range' }>();
  const input = useRef<HTMLInputElement>(null);
  const hintId = useId();
  const editing = draft?.value === value && draft.locale === locale ? draft : undefined;
  const shown = editing?.text ?? formatDateTime(value, kind, locale);
  const problem = editing?.problem ?? (value && !isDateTimeValue(value, kind) ? 'format'
    : value && !inDateTimeRange(value, min, max) ? 'range' : undefined);
  const invalid = problem !== undefined;
  const example = dateTimeExample(kind, locale);
  const error = t(problem === 'range' ? 'dateTimeOutOfRange' : 'dateTimeInvalid', { example });
  const choose = t(kind === 'time' ? 'dateTimeChooseTime' : 'dateTimeChooseDate');
  const triggerLabel = value ? t('dateTimeChangeValue', { choose, value: formatDateTime(value, kind, locale) }) : choose;
  const PickerIcon = kind === 'time' ? Clock : CalendarDays;

  useLayoutEffect(() => {
    input.current?.setCustomValidity(invalid ? error : '');
    onInvalidChange?.(invalid);
  }, [error, invalid, onInvalidChange]);

  function changeText(text: string) {
    const next = parseDateTime(text, kind, locale);
    const problem = next === null ? 'format' : next && !inDateTimeRange(next, min, max) ? 'range' : undefined;
    // The recurring slot editor validates an empty time while entry is incomplete,
    // as it did with the native time value. Keep the draft visible during that edit.
    const committed = problem ? (kind === 'time' ? '' : value) : (next ?? '');
    setDraft({ text, value: committed, locale, problem });
    if (!problem || kind === 'time') onChange(committed);
  }

  function commit(next: string) {
    setDraft(undefined);
    onChange(next);
    setOpen(false);
  }

  return (
    <Popover open={open} onOpenChange={setOpen} modal>
      <PopoverAnchor asChild>
        <div className={cn('relative h-10 min-w-0 max-w-full max-sm:min-h-10', className)}>
          <Input
            {...props}
            ref={input}
            type="text"
            autoComplete="off"
            spellCheck={false}
            disabled={disabled}
            required={required}
            aria-invalid={invalid || externalInvalid || undefined}
            aria-describedby={[describedBy, hintId].filter(Boolean).join(' ')}
            className={cn(
              'h-full min-h-9 min-w-0 tabular-nums max-sm:min-h-10',
              shown && !disabled && !required ? 'pr-[4.25rem] max-sm:pr-[5.5rem]' : 'pr-10 max-sm:pr-12',
            )}
            placeholder={example}
            value={shown}
            onChange={event => changeText(event.target.value)}
            onBlur={() => { if (!invalid) setDraft(undefined); }}
            onInvalid={event => event.preventDefault()}
            onKeyDown={event => {
              if (event.altKey && event.key === 'ArrowDown') {
                event.preventDefault();
                setOpen(true);
              }
            }}
          />
          <div className="absolute inset-y-0 right-1 flex items-center gap-0.5">
            {shown && !disabled && !required && (
              <IconButton label={t('dateTimeClear')} className="size-8" tooltip={false}
                onClick={() => { commit(''); input.current?.focus(); }}>
                <X className="size-3.5" />
              </IconButton>
            )}
            <PopoverTrigger asChild>
              <IconButton label={triggerLabel} className="size-8" tooltip={false} disabled={disabled}>
                <PickerIcon className="size-4" />
              </IconButton>
            </PopoverTrigger>
          </div>
        </div>
      </PopoverAnchor>
      <span id={hintId} className="sr-only">{invalid ? error : t('dateTimeExample', { example })}</span>
      {invalid && <p aria-hidden="true" className="mt-1 text-xs text-destructive">{error}</p>}
      {open && (
        <PopoverContent aria-label={choose} collisionPadding={12} onOpenAutoFocus={event => event.preventDefault()}
          className="w-80 max-w-[calc(100vw-1.5rem)] max-h-[var(--radix-popover-content-available-height)] overflow-y-auto p-3 max-sm:w-[max(20rem,var(--radix-popover-trigger-width))]">
          <Suspense fallback={<p role="status" className="p-2 text-sm text-muted-foreground">{t('loading')}</p>}>
            <PickerPanel kind={kind} locale={locale} value={value} min={min} max={max}
              onSelect={commit} onCancel={() => setOpen(false)} />
          </Suspense>
        </PopoverContent>
      )}
    </Popover>
  );
}
