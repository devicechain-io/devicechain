// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, expect, it, vi } from 'vitest';

import { Modal } from './modal';
import { NumberField } from './number-field';
import { Popup } from './popup';
import { Select } from './select';
import { TooltipScope } from './tooltip';

afterEach(cleanup);

it('keeps focus on the modal panel when no child is tabbable', () => {
  const dismiss = vi.fn();
  const board = (open: boolean) => <>
    <button type="button">Open incident</button>
    <button type="button">Board action</button>
    {open && <Modal aria-label="Incident" onDismiss={dismiss}>Incident details</Modal>}
  </>;
  const view = render(board(false));
  const opener = screen.getByRole('button', { name: 'Open incident' });
  opener.focus();
  view.rerender(board(true));
  const panel = screen.getByRole('dialog', { name: 'Incident' });
  expect(document.activeElement).toBe(panel);

  for (const shiftKey of [false, true]) {
    expect(fireEvent.keyDown(panel, { key: 'Tab', shiftKey, cancelable: true })).toBe(false);
    expect(document.activeElement).toBe(panel);
  }
  screen.getByRole('button', { name: 'Board action' }).focus();
  expect(document.activeElement).toBe(panel);

  fireEvent.keyDown(panel, { key: 'Escape' });
  expect(dismiss).toHaveBeenCalledTimes(1);
  view.rerender(board(false));
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(document.activeElement).toBe(opener);
});

it('allows focus in a portalled popup owned by the modal', () => {
  function Incident() {
    const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
    return <>
      <button type="button">Board action</button>
      <Modal aria-label="Incident" onDismiss={() => {}}>
        <button type="button" onClick={(event) => setAnchor(event.currentTarget)}>Add note</button>
        {anchor && <Popup anchor={anchor}><input aria-label="Note" /></Popup>}
      </Modal>
    </>;
  }
  render(<Incident />);
  const panel = screen.getByRole('dialog', { name: 'Incident' });
  const trigger = within(panel).getByRole('button', { name: 'Add note' });
  expect(document.activeElement).toBe(trigger);
  fireEvent.click(trigger);
  const field = screen.getByRole('textbox', { name: 'Note' });
  expect(panel.contains(field)).toBe(false);
  field.focus();
  expect(document.activeElement).toBe(field);

  screen.getByRole('button', { name: 'Board action' }).focus();
  expect(panel.contains(document.activeElement) || document.activeElement === field).toBe(true);
});

it('uses the first Escape for the open select and the second for the modal', () => {
  const dismiss = vi.fn();
  function Incident() {
    const [open, setOpen] = useState(false);
    return <>
      <button type="button" onClick={() => setOpen(true)}>Open incident</button>
      {open && <Modal aria-label="Incident" onDismiss={() => { dismiss(); setOpen(false); }}>
        <Select aria-label="Machine" value="first" onValueChange={() => {}}
          options={[{ value: 'first', label: 'First' }, { value: 'second', label: 'Second' }]} />
      </Modal>}
    </>;
  }
  render(<Incident />);
  const opener = screen.getByRole('button', { name: 'Open incident' });
  opener.focus();
  fireEvent.click(opener);
  const panel = screen.getByRole('dialog', { name: 'Incident' });
  const select = within(panel).getByRole('combobox', { name: 'Machine' });
  expect(document.activeElement).toBe(select);
  fireEvent.keyDown(select, { key: 'ArrowDown' });
  expect(screen.getByRole('listbox')).toBeTruthy();

  fireEvent.keyDown(select, { key: 'Escape' });
  expect(screen.queryByRole('listbox')).toBeNull();
  expect(screen.getByRole('dialog', { name: 'Incident' })).toBe(panel);
  expect(document.activeElement).toBe(select);
  expect(dismiss).not.toHaveBeenCalled();

  fireEvent.keyDown(select, { key: 'Escape' });
  expect(dismiss).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(document.activeElement).toBe(opener);
});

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

it('reads frame tooltip text on keyboard focus and dismisses it with Escape', () => {
  const view = render(<TooltipScope attribute="data-widget-frame-tooltip"><div>
    <span tabIndex={0} data-widget-frame-tooltip="Boiler 3">Boiler</span>
  </div></TooltipScope>);
  const trigger = view.getByText('Boiler');
  fireEvent.focus(trigger);
  expect(view.getByRole('tooltip', { hidden: true }).textContent).toBe('Boiler 3');
  fireEvent.keyDown(trigger, { key: 'Escape' });
  expect(view.queryByRole('tooltip', { hidden: true })).toBeNull();
});
