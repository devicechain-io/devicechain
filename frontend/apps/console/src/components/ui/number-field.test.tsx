// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import i18n from 'i18next';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { NumberField } from './number-field';

afterEach(async () => {
  cleanup();
  await i18n.changeLanguage('en');
});

describe('NumberField', () => {
  it('keeps an incomplete draft visible without overwriting the committed value', () => {
    const onValueChange = vi.fn();
    const { rerender } = render(<NumberField aria-label="Limit" value="12" onValueChange={onValueChange} />);
    const input = screen.getByRole<HTMLInputElement>('spinbutton', { name: 'Limit' });
    fireEvent.change(input, { target: { value: '12e-' } });
    fireEvent.blur(input);
    expect(onValueChange).not.toHaveBeenCalled();
    expect(input.value).toBe('12e-');
    expect(input.getAttribute('aria-invalid')).toBe('true');
    expect(input.checkValidity()).toBe(false);
    rerender(<NumberField aria-label="Limit" value="10" onValueChange={onValueChange} />);
    expect(input.value).toBe('10');
    fireEvent.change(input, { target: { value: '' } });
    expect(onValueChange).toHaveBeenLastCalledWith('');
  });

  it('preserves digits in edits and exact decimal steps, even past the safe integer range', () => {
    function Field() {
      const [value, setValue] = useState('');
      return <NumberField aria-label="Limit" value={value} onValueChange={setValue} step="0.01" />;
    }
    render(<Field />);
    const input = screen.getByRole<HTMLInputElement>('spinbutton');
    expect(input.inputMode).toBe('decimal');
    const value = '9007199254740993.1200';
    fireEvent.change(input, { target: { value } });
    fireEvent.wheel(input, { deltaY: -100 });
    fireEvent.blur(input);
    expect(input.value).toBe(value);
    fireEvent.keyDown(input, { key: 'ArrowUp' });
    expect(input.value).toBe('9007199254740993.13');
    fireEvent.keyDown(input, { key: 'ArrowDown' });
    expect(input.value).toBe('9007199254740993.12');
  });

  it('keeps the native form constraints and serializes the canonical text', async () => {
    await i18n.changeLanguage('es');
    const { container } = render(
      <form><NumberField aria-label="Limit" defaultValue="1.5" name="limit" min="1" max="2" step="0.25" required /></form>,
    );
    const form = container.querySelector('form')!;
    const input = screen.getByRole<HTMLInputElement>('spinbutton');
    fireEvent.change(input, { target: { value: '1,75' } });
    expect(form.checkValidity()).toBe(true);
    expect(new FormData(form).get('limit')).toBe('1.75');
    for (const invalid of ['', '1e-', '1,8', '2,25']) {
      fireEvent.change(input, { target: { value: invalid } });
      expect(form.checkValidity()).toBe(false);
    }
    await act(async () => form.reset());
    expect(input.value).toBe('1.5');
    expect(form.checkValidity()).toBe(true);
  });

  it('can report an incomplete edit as empty to the caller while keeping the draft visible', () => {
    function Field() {
      const [value, setValue] = useState('17');
      return <NumberField aria-label="Limit" value={value} onValueChange={setValue} emptyOnInvalid />;
    }
    render(<Field />);
    const input = screen.getByRole<HTMLInputElement>('spinbutton');
    expect(input.inputMode).toBe('numeric');
    fireEvent.change(input, { target: { value: '-.' } });
    expect(input.value).toBe('-.');
    expect(input.getAttribute('aria-invalid')).toBe('true');
  });
});
