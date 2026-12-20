// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useId, useLayoutEffect, useRef, useState, type ComponentProps } from 'react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Input } from './input';
import { numberConstraints, parseNumber, stepNumber } from './number-field-value';
import { useNumberValidityReport } from './number-validity';

type NumberFieldProps = Omit<ComponentProps<typeof Input>,
  'type' | 'value' | 'defaultValue' | 'onChange' | 'onInvalid' | 'step' | 'ref'> & {
  value?: string | number;
  defaultValue?: string | number;
  step?: string | number;
  onValueChange?: (text: string) => void;
  /** For editors that used the native empty value when an incomplete edit reached their validator. */
  emptyOnInvalid?: boolean;
  /** Commit on blur or Enter in editors that reconcile the draft separately. */
  onCommit?: (text: string) => void;
};

export function NumberField({
  value, defaultValue, name, min, max, step, required, disabled, readOnly, className,
  onValueChange, emptyOnInvalid, onCommit, onBlur, onKeyDown, inputMode,
  'aria-describedby': describedBy, 'aria-invalid': externalInvalid, ...props
}: NumberFieldProps) {
  const { t, i18n } = useTranslation('common');
  const input = useRef<HTMLInputElement>(null);
  const messageId = useId();
  const reportValidity = useNumberValidityReport();
  const [local, setLocal] = useState(String(defaultValue ?? ''));
  const [draft, setDraft] = useState<{ text: string; value: string; emptyFrom?: string }>();
  const [submitted, setSubmitted] = useState(false);
  const [validatingForm, setValidatingForm] = useState(false);
  const committed = String(value ?? local);
  const initial = useRef(committed);
  const decimalMark = new Intl.NumberFormat(i18n?.language || 'en')
    .formatToParts(1.1).find(part => part.type === 'decimal')?.value ?? '.';
  const normalize = (text: string) => text.replace(decimalMark, '.');
  const shown = draft && (draft.value === committed || draft.emptyFrom === committed) ? draft.text : committed;
  const raw = normalize(shown);
  const parsed = parseNumber(raw);
  const constraints = numberConstraints(min, max, step, String(defaultValue ?? initial.current));
  const problem = raw && !parsed ? 'numberFieldInvalid'
    : parsed ? constraints.problem(parsed)
    : required && submitted ? 'numberFieldRequired' : undefined;
  const error = problem ? t(problem) : '';
  const showError = !disabled && !readOnly && (validatingForm || problem === 'numberFieldInvalid') && !!error;

  // Tell an enclosing scope (an editor that does not submit a form) that this field holds text no
  // value was taken from, so it can refuse to save the previous number.
  const unreadable = !disabled && !readOnly && problem === 'numberFieldInvalid';
  useEffect(() => {
    if (!reportValidity) return;
    reportValidity(messageId, unreadable);
    return () => reportValidity(messageId, false);
  }, [reportValidity, messageId, unreadable]);

  useLayoutEffect(() => {
    const field = input.current;
    if (field) {
      field.setCustomValidity(error);
      setValidatingForm(!!field.form && !field.form.noValidate);
    }
  }, [error, props.form]);

  useLayoutEffect(() => {
    const form = input.current?.form;
    if (!form) return;
    const reset = (event: Event) => queueMicrotask(() => {
      if (event.defaultPrevented) return;
      setSubmitted(false);
      setDraft(undefined);
      setLocal(String(defaultValue ?? ''));
    });
    form.addEventListener('reset', reset);
    return () => form.removeEventListener('reset', reset);
  }, [defaultValue, props.form]);

  function edit(text: string) {
    const next = normalize(text);
    const valid = next === '' || parseNumber(next) !== undefined;
    const emitted = valid ? next : emptyOnInvalid ? '' : undefined;
    let expected = emitted ?? committed;
    // Numeric callers may convert immediately. Keep spelling when that conversion
    // represents the same value, and let caller-side clamps replace the draft.
    if (typeof value === 'number' && emitted !== undefined) {
      expected = String(Number(emitted));
    }
    setDraft({ text, value: expected, emptyFrom: next === '' ? committed : undefined });
    if (emitted === undefined) return;
    if (value === undefined) setLocal(emitted);
    onValueChange?.(emitted);
  }

  function commit() {
    if (raw !== '' && !parsed) return;
    if (onCommit) {
      setDraft(undefined);
      onCommit(raw);
    }
  }

  return (
    <>
      <Input
        {...props}
        ref={input}
        type="text"
        role="spinbutton"
        autoComplete="off"
        spellCheck={false}
        inputMode={inputMode ?? (constraints.wholeStep ? 'numeric' : 'decimal')}
        min={min}
        max={max}
        step={step}
        required={required}
        disabled={disabled}
        readOnly={readOnly}
        className={cn('tabular-nums aria-invalid:border-destructive', className)}
        aria-valuemin={constraints.min}
        aria-valuemax={constraints.max}
        aria-valuenow={parsed ? Number(raw) : undefined}
        aria-valuetext={parsed ? shown : undefined}
        aria-invalid={showError || externalInvalid || undefined}
        aria-describedby={[describedBy, showError ? messageId : undefined].filter(Boolean).join(' ') || undefined}
        value={shown}
        onChange={event => edit(event.target.value)}
        onBlur={event => {
          commit();
          onBlur?.(event);
        }}
        onInvalid={event => {
          event.preventDefault();
          setSubmitted(true);
        }}
        onKeyDown={event => {
          onKeyDown?.(event);
          if (event.defaultPrevented || disabled || readOnly || event.nativeEvent.isComposing) return;
          if (event.key === 'Enter') commit();
          if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
          if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
            event.preventDefault();
            const next = stepNumber(parsed, constraints, event.key === 'ArrowUp' ? 1 : -1);
            if (next !== undefined) edit(next);
          }
        }}
      />
      {name && <input type="hidden" name={name} form={props.form} disabled={disabled} value={parsed ? raw : ''} />}
      {showError && <span id={messageId} aria-hidden="true" className="block text-xs text-destructive">{error}</span>}
    </>
  );
}
