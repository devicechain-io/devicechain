// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ComponentPropsWithRef } from 'react';
import { TextField } from './base';

export function isNumericText(value: string) {
  return /^-?(?:\d+(?:\.\d+)?|\.\d+)(?:e[+-]?\d+)?$/i.test(value) && Number.isFinite(Number(value));
}

export function NumberField({ value, min, max, step, onValueChange, ...props }:
  Omit<ComponentPropsWithRef<'input'>, 'value' | 'onChange' | 'min' | 'max' | 'step'> & {
    value: string;
    min?: number;
    max?: number;
    step?: number;
    onValueChange: (value: string) => void;
  }) {
  const number = isNumericText(value) ? Number(value) : undefined;
  return <TextField {...props} type="text" role="spinbutton" inputMode="decimal" value={value}
    aria-valuemin={min} aria-valuemax={max} aria-valuenow={number}
    onChange={(event) => onValueChange(event.target.value)}
    onKeyDown={(event) => {
      if (step === undefined || (event.key !== 'ArrowUp' && event.key !== 'ArrowDown')) return;
      event.preventDefault();
      const delta = event.key === 'ArrowUp' ? step : -step;
      const next = Math.min(max ?? Infinity, Math.max(min ?? -Infinity, (number ?? 0) + delta));
      onValueChange(String(next));
    }} />;
}
