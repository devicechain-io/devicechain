// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A whole-number field that is a plain text input underneath. The browser's own number control
// brings spinner arrows, wheel changes and per-browser parsing; this one takes digits only, shows
// the numeric keyboard on a phone and reports 0 when empty (callers validate the range).

import * as React from 'react';

import { Input } from './input';

type InputProps = React.ComponentPropsWithoutRef<typeof Input>;

export interface IntegerInputProps extends Omit<InputProps, 'value' | 'onChange' | 'type' | 'inputMode' | 'min' | 'max'> {
  value: number | undefined;
  onChange: (value: number) => void;
}

export const IntegerInput = React.forwardRef<HTMLInputElement, IntegerInputProps>(({ value, onChange, ...props }, ref) => (
  <Input
    {...props}
    ref={ref}
    type="text"
    inputMode="numeric"
    autoComplete="off"
    value={value ? String(value) : ''}
    onChange={(event) => onChange(Number(event.target.value.replace(/\D/g, '')))}
  />
));
IntegerInput.displayName = 'IntegerInput';
