// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId } from 'react';
import { Checkbox } from './checkbox';
import { cn } from '@/lib/utils';

interface CheckboxFieldProps {
  label: React.ReactNode;
  /** Help under the label, read out as the checkbox's description. */
  hint?: React.ReactNode;
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
  id?: string;
  className?: string;
  'data-shot'?: string;
}

/** A checkbox with its label beside it and its help under the label. */
export function CheckboxField({ label, hint, checked, onChange, disabled, id, className, ...rest }: CheckboxFieldProps) {
  const base = useId();
  return (
    <label
      {...rest}
      className={cn(
        'flex min-w-0 items-start gap-2 text-sm text-foreground',
        disabled ? 'cursor-not-allowed text-muted-foreground' : 'cursor-pointer',
        className,
      )}
    >
      <Checkbox
        id={id}
        className="mt-0.5"
        checked={checked}
        disabled={disabled}
        onCheckedChange={(v) => onChange(v === true)}
        aria-labelledby={`${base}-label`}
        aria-describedby={hint ? `${base}-hint` : undefined}
      />
      <span className="min-w-0 wrap-anywhere">
        <span id={`${base}-label`}>{label}</span>
        {hint && <span id={`${base}-hint`} className="block text-xs text-muted-foreground">{hint}</span>}
      </span>
    </label>
  );
}
