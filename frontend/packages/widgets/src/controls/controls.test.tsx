// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, within } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { NumberField } from './number-field';
import { Popup } from './popup';
import { Select } from './select';
import { TooltipScope } from './tooltip';

afterEach(cleanup);

it('puts the popup in the shadow root and lets a keyboard choose across the popup boundary', () => {
  const host = document.body.appendChild(document.createElement('div'));
  const shadow = host.attachShadow({ mode: 'open' });
  const container = shadow.appendChild(document.createElement('div'));
  const pick = vi.fn();
  const view = render(<Select aria-label="Machine" value="first" onValueChange={pick}
    options={[{ value: 'first', label: 'First' }, { value: 'second', label: 'Second' }]} />, { container });
  try {
    const button = within(container).getByRole('combobox');
    button.focus();
    fireEvent.keyDown(button, { key: 'ArrowDown' });
    const popup = shadow.querySelector('[role="listbox"]')!;
    expect(popup).not.toBeNull();
    expect(document.querySelector('[role="listbox"]')).toBeNull();
    expect(shadow.activeElement).toBe(button);
    fireEvent.keyDown(button, { key: 'End' });
    fireEvent.keyDown(button, { key: 'Enter' });
    expect(pick).toHaveBeenCalledExactlyOnceWith('second');
    expect(shadow.querySelector('[role="listbox"]')).toBeNull();
  } finally {
    view.unmount();
    host.remove();
  }
});

it('preserves the text of a decimal beyond binary floating-point precision and ignores the wheel', () => {
  const value = '9007199254740993.01';
  const change = vi.fn();
  const view = render(<NumberField aria-label="Value" value={value} onValueChange={change} />);
  const field = view.getByRole('spinbutton') as HTMLInputElement;
  field.focus();
  fireEvent.wheel(field, { deltaY: -100 });
  expect(field.value).toBe(value);
  expect(change).not.toHaveBeenCalled();
});

it('opens the select popup inside the fullscreen element', () => {
  const stage = document.body.appendChild(document.createElement('div'));
  Object.defineProperty(document, 'fullscreenElement', { configurable: true, get: () => stage });
  try {
    const view = render(<Select aria-label="Machine" value="first" onValueChange={() => {}}
      options={[{ value: 'first', label: 'First' }, { value: 'second', label: 'Second' }]} />, { container: stage.appendChild(document.createElement('div')) });
    const button = within(stage).getByRole('combobox');
    fireEvent.keyDown(button, { key: 'ArrowDown' });
    const popup = document.querySelector('[role="listbox"]')!;
    expect(popup).not.toBeNull();
    expect(stage.contains(popup)).toBe(true);
    view.unmount();
  } finally {
    Reflect.deleteProperty(document, 'fullscreenElement');
    stage.remove();
  }
});

it('carries an open popup into and out of fullscreen with its typed value, focus and caret, and stops following on unmount', () => {
  const anchor = document.body.appendChild(document.createElement('button'));
  const stage = document.body.appendChild(document.createElement('div'));
  const fullscreen = (on: boolean) => {
    if (on) Object.defineProperty(document, 'fullscreenElement', { configurable: true, get: () => stage });
    else Reflect.deleteProperty(document, 'fullscreenElement');
    document.dispatchEvent(new Event('fullscreenchange'));
  };
  try {
    const view = render(<Popup anchor={anchor}><input aria-label="From" defaultValue="" /></Popup>);
    const input = document.querySelector<HTMLInputElement>('input[aria-label="From"]')!;
    expect(document.body.contains(input)).toBe(true);
    fireEvent.change(input, { target: { value: '2026-12-08 07:15' } });
    input.focus();
    input.setSelectionRange(3, 7);

    fullscreen(true);
    expect(stage.contains(input)).toBe(true);
    expect(input.value).toBe('2026-12-08 07:15');
    expect(document.activeElement).toBe(input);
    expect([input.selectionStart, input.selectionEnd]).toEqual([3, 7]);

    fullscreen(false);
    expect(stage.contains(input)).toBe(false);
    expect(document.body.contains(input)).toBe(true);
    expect(input.value).toBe('2026-12-08 07:15');
    expect(document.activeElement).toBe(input);

    view.unmount();
    expect(document.querySelector('input[aria-label="From"]')).toBeNull();
    fullscreen(true);
    expect(stage.childElementCount).toBe(0);
  } finally {
    fullscreen(false);
    stage.remove();
    anchor.remove();
  }
});

it('replaces a frame title attribute with the board tooltip on hover and on keyboard focus', () => {
  const view = render(<TooltipScope attribute="data-widget-frame-tooltip"><div>
    <span tabIndex={0} title="Boiler 3" data-widget-frame-tooltip="Boiler 3">Boiler</span>
    <span tabIndex={0} title="Pump" data-widget-frame-tooltip="Pump">Pump</span>
  </div></TooltipScope>);
  const [boiler, pump] = Array.from(view.container.querySelectorAll('span'));
  fireEvent.pointerOver(boiler, { pointerType: 'mouse' });
  expect(boiler.hasAttribute('title')).toBe(false);
  expect(pump.getAttribute('title')).toBe('Pump');
  fireEvent.focus(pump);
  expect(pump.hasAttribute('title')).toBe(false);
  expect(document.body.textContent).toContain('Pump');
});
