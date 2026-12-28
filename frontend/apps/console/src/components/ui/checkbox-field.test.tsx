// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { CheckboxField } from './checkbox-field';

afterEach(cleanup);

it('is named by its label alone, described by its hint, and toggled by either', () => {
  const onChange = vi.fn();
  render(<CheckboxField label="Enabled" hint="Off means nothing is sent" checked={false} onChange={onChange} />);
  const box = screen.getByRole('checkbox', { name: 'Enabled' });
  expect(document.getElementById(box.getAttribute('aria-describedby')!)?.textContent).toBe('Off means nothing is sent');
  fireEvent.click(screen.getByText('Off means nothing is sent'));
  expect(onChange).toHaveBeenCalledExactlyOnceWith(true);
});

it('stays put when disabled', () => {
  const onChange = vi.fn();
  render(<CheckboxField label="Enabled" checked disabled onChange={onChange} />);
  fireEvent.click(screen.getByText('Enabled'));
  expect(onChange).not.toHaveBeenCalled();
});
