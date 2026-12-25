// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { DateTimeField } from './date-time-field';

afterEach(cleanup);

it.each(['en', 'es', 'de', 'zh'])('shows one hint and a two-digit 24-hour time in %s', (locale) => {
  const view = render(<DateTimeField aria-label="Start" locale={locale} value="2026-10-22T07:00" onValueChange={() => {}} />);
  const input = view.getByRole('textbox') as HTMLInputElement;
  expect(input.placeholder).toBe('YYYY-MM-DD HH:MM');
  expect(input.value).toBe('2026-10-22 07:00');
});

it.each(['2026-10-22 7:00', '2026-10-22 07:00'])('accepts %s typed by hand as 07:00', (typed) => {
  const change = vi.fn();
  const view = render(<DateTimeField aria-label="Start" locale="es" value="" onValueChange={change} />);
  fireEvent.change(view.getByRole('textbox'), { target: { value: typed } });
  expect(change).toHaveBeenLastCalledWith('2026-10-22T07:00');
});
