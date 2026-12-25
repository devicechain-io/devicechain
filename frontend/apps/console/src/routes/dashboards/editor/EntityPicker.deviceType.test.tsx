// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The device-type kind of EntityPicker: search by name or token, names shown, the TOKEN stored,
// a stored token the catalogue lacks named as unknown (never dropped), and no accusation of
// "unknown" from a read that proves nothing (still loading, failed, or only the first page).
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { listDeviceTypes, getDeviceType } = vi.hoisted(() => ({ listDeviceTypes: vi.fn(), getDeviceType: vi.fn() }));
vi.mock('@/lib/api/device-management', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/api/device-management')>()),
  listDeviceTypes,
  getDeviceType,
  listDevices: vi.fn(),
}));

import { EntityPicker } from './EntityPicker';

afterEach(cleanup);
beforeEach(() => {
  listDeviceTypes.mockReset();
  getDeviceType.mockReset();
  getDeviceType.mockRejectedValue(new Error('getDeviceType not stubbed for this test'));
  listDeviceTypes.mockResolvedValue({
    results: [
      { token: 'thermostat', name: 'Thermostat' },
      { token: 'pump-3', name: 'Booster pump' },
      { token: 'bare', name: null },
    ],
    pagination: { totalRecords: 3 },
  });
});

// The clear affordance is itself role=button once a value is chosen, so name the trigger by its marker.
const trigger = () => document.querySelector<HTMLElement>('[data-shot="combobox"]')!;
const open = () => fireEvent.click(trigger());
const optionTokens = () =>
  [...document.querySelectorAll('[data-shot="combobox-option"]')].map((o) => o.getAttribute('data-shot-value'));

describe('EntityPicker kind="deviceType"', () => {
  it('lists names, searches by name and by token, and stores the token', async () => {
    const onChange = vi.fn();
    render(<EntityPicker kind="deviceType" value="" onChange={onChange} />);
    await waitFor(() => expect(trigger().textContent).toContain('Select device type'));
    open();
    await waitFor(() => expect(optionTokens()).toEqual(['thermostat', 'pump-3', 'bare']));
    expect(document.body.textContent).toContain('Booster pump');

    const search = screen.getByPlaceholderText('Search device types…');
    fireEvent.change(search, { target: { value: 'booster' } });
    expect(optionTokens()).toEqual(['pump-3']);
    fireEvent.change(search, { target: { value: 'thermo' } });
    expect(optionTokens()).toEqual(['thermostat']);

    fireEvent.click(document.querySelector('[data-shot-value="thermostat"]')!);
    expect(onChange).toHaveBeenCalledWith('thermostat');
  });

  it('is operable from the keyboard: arrows move, Enter chooses', async () => {
    const onChange = vi.fn();
    render(<EntityPicker kind="deviceType" value="" onChange={onChange} ariaLabel="Device type 1" />);
    await waitFor(() => expect(listDeviceTypes).toHaveBeenCalled());
    open();
    await waitFor(() => expect(optionTokens().length).toBe(3));
    const search = screen.getByPlaceholderText('Search device types…');
    fireEvent.keyDown(search, { key: 'ArrowDown' });
    fireEvent.keyDown(search, { key: 'Enter' });
    expect(onChange).toHaveBeenCalledWith('pump-3');
  });

  it('names its control: the trigger carries the label and the current choice', async () => {
    render(<EntityPicker kind="deviceType" value="thermostat" onChange={vi.fn()} ariaLabel="Device type 1" />);
    await waitFor(() => expect(trigger().textContent).toContain('Thermostat'));
    const t = trigger();
    const names = t
      .getAttribute('aria-labelledby')!
      .split(' ')
      .map((id) => document.getElementById(id)?.textContent);
    expect(names.join(' ')).toContain('Device type 1');
    expect(names.join(' ')).toContain('Thermostat');
  });

  it('shows a stored token the catalogue lacks as "unknown type <token>" and still offers it', async () => {
    render(<EntityPicker kind="deviceType" value="retired" onChange={vi.fn()} />);
    // Until the read answers, the bare token: nothing is known yet.
    expect(trigger().textContent).toContain('retired');
    expect(trigger().textContent).not.toContain('unknown');
    await waitFor(() => expect(trigger().textContent).toContain('unknown type retired'));
    open();
    expect(optionTokens()).toContain('retired');
  });

  it('wraps unknown tokens and only shows a tooltip for a clipped name', async () => {
    const token = 'a-long-retired-device-type-token-that-would-not-fit-in-a-narrow-row';
    render(<EntityPicker kind="deviceType" value={token} onChange={vi.fn()} />);
    await waitFor(() => expect(trigger().textContent).toContain(`unknown type ${token}`));
    const label = trigger().querySelector('span')!;
    expect(label.className).not.toContain('truncate');
    expect(label.className).toContain('break-all');
    fireEvent.focus(trigger());
    expect(screen.queryByRole('tooltip')).toBeNull();
    // A name that resolves keeps the single-line form, with the full name on hover.
    cleanup();
    render(<EntityPicker kind="deviceType" value="thermostat" onChange={vi.fn()} />);
    await waitFor(() => expect(trigger().textContent).toContain('Thermostat'));
    expect(trigger().querySelector('span')!.className).toContain('truncate');
    fireEvent.focus(trigger());
    expect(screen.queryByRole('tooltip')).toBeNull();
    const selected = trigger().querySelector('span')!;
    Object.defineProperty(selected, 'clientWidth', { value: 20 });
    Object.defineProperty(selected, 'scrollWidth', { value: 70 });
    fireEvent.blur(trigger());
    fireEvent.focus(trigger());
    expect(screen.getByRole('tooltip').textContent).toBe('Thermostat');
  });

  it('loads and offers a stored type on a later page', async () => {
    const rows = Array.from({ length: 201 }, (_, i) => ({ token: `type-${i}`, name: `Type ${i}` }));
    rows[200] = { token: 'on-page-two', name: 'Chiller' };
    listDeviceTypes.mockImplementation(async ({ pageNumber, pageSize }) => ({
      results: rows.slice((pageNumber - 1) * pageSize, pageNumber * pageSize), pagination: { totalRecords: rows.length },
    }));
    render(<EntityPicker kind="deviceType" value="on-page-two" onChange={vi.fn()} />);
    await waitFor(() => expect(trigger().textContent).toContain('Chiller'));
    expect(listDeviceTypes).toHaveBeenLastCalledWith({ pageNumber: 2, pageSize: 200 });
    expect(getDeviceType).not.toHaveBeenCalled();
    open();
    expect(optionTokens()).toContain('on-page-two');
  });

  it('does not call a stored token unknown when a later page fails', async () => {
    listDeviceTypes.mockImplementation(async ({ pageNumber }) => {
      if (pageNumber === 2) throw new Error('second page refused');
      return { results: Array.from({ length: 200 }, (_, i) => ({ token: `type-${i}` })), pagination: { totalRecords: 201 } };
    });
    render(<EntityPicker kind="deviceType" value="on-page-two" onChange={vi.fn()} />);
    await screen.findByRole('alert');
    expect(trigger().textContent).toContain('on-page-two');
    expect(trigger().textContent).not.toContain('unknown');
    expect(trigger().hasAttribute('disabled')).toBe(true);
  });

  it('does not look up a token the page already holds, nor any token when the page was whole', async () => {
    render(<EntityPicker kind="deviceType" value="retired" onChange={vi.fn()} />);
    await waitFor(() => expect(trigger().textContent).toContain('unknown type retired'));
    expect(getDeviceType).not.toHaveBeenCalled();
  });

  it('does not call a token unknown when the read failed', async () => {
    listDeviceTypes.mockRejectedValue(new Error('boom'));
    render(<EntityPicker kind="deviceType" value="thermostat" onChange={vi.fn()} />);
    await waitFor(() => expect(listDeviceTypes).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 20));
    expect(trigger().textContent).toContain('thermostat');
    expect(trigger().textContent).not.toContain('unknown');
  });

  it('says the load failed, rather than that there are no device types', async () => {
    listDeviceTypes.mockRejectedValue(new Error('boom'));
    render(<EntityPicker kind="deviceType" value="" onChange={vi.fn()} />);
    await waitFor(() => expect(listDeviceTypes).toHaveBeenCalled());
    open();
    await screen.findByText('Failed to load device types.');
  });

  it('fits a 390 px column: the trigger fills it and truncates rather than widening it', async () => {
    window.innerWidth = 390;
    render(
      <div style={{ width: 358 }} className="min-w-0">
        <EntityPicker kind="deviceType" value="thermostat" onChange={vi.fn()} />
      </div>,
    );
    await waitFor(() => expect(trigger().textContent).toContain('Thermostat'));
    const t = trigger();
    // jsdom does no layout, so assert the classes that make the layout hold at that width.
    expect(t.className).toContain('w-full');
    expect(t.querySelector('span')!.className).toContain('truncate');
  });
});
