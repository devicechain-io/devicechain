// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError } from '@devicechain/client';
import {
  effectiveBindings, parseDashboardDefinition, resolveWidgetDatasource, SyntheticDataSource,
  type DashboardInventory, type InventoryPage, type InventoryRow,
} from '@devicechain/dashboards';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { useMemo, useState } from 'react';
import { afterEach, expect, it, vi } from 'vitest';

import { DashboardRenderer } from './dashboard-renderer';
import { useBoundDevices } from './use-bound-devices';

const definition = parseDashboardDefinition({
  schemaVersion: 3, title: 'Fleet', inventorySlot: 'focus', canvas: {}, widgets: [],
  slots: {
    focus: { type: 'device', defaultBinding: { kind: 'device', deviceToken: 'original' } },
    unrelated: { type: 'device', defaultBinding: { kind: 'device', deviceToken: 'untouched' } },
  },
});
const hub = new SyntheticDataSource();
const base = effectiveBindings(definition);
const resolver = { deviceExists: async () => true };

function View({ source, optedIn = true }: { source?: DashboardInventory; optedIn?: boolean }) {
  const [search, setSearch] = useState('');
  const [def] = useState(() => optedIn ? definition : { ...definition, inventorySlot: undefined });
  const { selection, select, clear, withoutClears } = useBoundDevices({ definition: def, resolver, address: { search, replaceSearch: setSearch } });
  const bindings = useMemo(() => withoutClears({ ...base, ...selection }), [selection, withoutClears]);
  const target = resolveWidgetDatasource({ kind: 'slot', slot: 'focus', measurements: [] }, bindings);
  return <>
    <DashboardRenderer definition={def} hub={hub} bindings={bindings} select={select} seedHistory={false}
      inventory={source ? { source, clear } : undefined} />
    <output data-testid="target">{target?.kind === 'device' ? target.deviceToken : target?.kind}</output>
    <output data-testid="other">{bindings.unrelated?.kind === 'device' ? bindings.unrelated.deviceToken : ''}</output>
    <output data-testid="link">{search}</output>
  </>;
}

const row = (token: string, name: string) => ({ token, name });
function fixture(): DashboardInventory {
  return {
    devices: vi.fn(async (page) => page === 1
      ? { rows: [row('original', 'First page device')], next: 2 }
      : { rows: [row('beyond', 'Beyond the first page')], next: null }),
    assets: vi.fn(async (parent) => ({ rows: parent === null ? [row('building', 'Building')]
      : parent === 'building' ? [row('floor', 'Floor')]
      : parent === 'floor' ? [row('room', 'Room')] : [], next: null })),
    assetDevices: vi.fn(async (asset) => ({ rows: [row(`${asset}-device`, `${asset} device`)], next: null })),
    groups: vi.fn(async () => ({ rows: [
      { ...row('static', 'Static group'), version: null },
      { ...row('dynamic', 'Published group'), version: 3 },
    ], next: null })),
    groupDevices: vi.fn(async (group) => ({ rows: [row(`${group.token}-device`, `${group.name} device`)], next: null })),
  };
}

const chooseMode = (key: 'Home' | 'End' | 'ArrowDown') => {
  const mode = screen.getByRole('combobox', { name: 'Browse by' });
  mode.focus();
  fireEvent.keyDown(mode, { key: 'Home' });
  fireEvent.keyDown(mode, { key });
  fireEvent.keyDown(mode, { key: 'Enter' });
};
const open = () => fireEvent.click(screen.getByRole('button', { name: 'Fleet inventory' }));
const pick = async (label: string) => fireEvent.click(await screen.findByRole('button', { name: label }));

afterEach(cleanup);

it('keeps boards without the opt-in byte-identical and makes no inventory reads', () => {
  const source = fixture();
  const { container, rerender } = render(<View optedIn={false} />);
  const plain = container.innerHTML;
  rerender(<View optedIn={false} source={source} />);
  expect(container.innerHTML).toBe(plain);
  expect(source.devices).not.toHaveBeenCalled();
  expect(screen.queryByRole('button', { name: 'Fleet inventory' })).toBeNull();
});

it('fetches the next server page and binds a device beyond the first page', async () => {
  const source = fixture();
  render(<View source={source} />);
  expect(source.devices).not.toHaveBeenCalled();
  open();
  await screen.findByRole('button', { name: 'First page device' });
  fireEvent.click(within(screen.getByRole('region', { name: 'Devices' })).getByRole('button', { name: 'Next' }));
  await pick('Beyond the first page');
  expect(source.devices).toHaveBeenNthCalledWith(2, 2, undefined, expect.any(AbortSignal));
  expect(screen.getByTestId('target').textContent).toBe('beyond');
  expect(screen.getByTestId('link').textContent).toContain('bind.focus=beyond');
});

it('loads two asset levels only after navigation and loads the chosen asset roster', async () => {
  const source = fixture();
  render(<View source={source} />);
  open();
  chooseMode('ArrowDown');
  await screen.findByRole('button', { name: 'Building' });
  expect(source.assets).toHaveBeenCalledExactlyOnceWith(null, 1, expect.any(AbortSignal));
  expect(source.assetDevices).not.toHaveBeenCalled();
  await pick('Building');
  await pick('Floor');
  await screen.findByRole('button', { name: 'Room' });
  expect(source.assets).toHaveBeenNthCalledWith(3, 'floor', 1, expect.any(AbortSignal));
  await pick('floor device');
  expect(screen.getByTestId('target').textContent).toBe('floor-device');
});

it('clears the previous group device and its link when switching groups', async () => {
  const source = fixture();
  render(<View source={source} />);
  open();
  chooseMode('End');
  await pick('Static group');
  await pick('Static group device');
  expect(screen.getByTestId('target').textContent).toBe('static-device');
  await pick('Published group');
  expect(screen.getByTestId('target').textContent).toBe('unbound');
  expect(screen.getByTestId('link').textContent).toBe('');
  expect(screen.getByTestId('other').textContent).toBe('untouched');
  expect(screen.queryByRole('button', { name: 'Static group device' })).toBeNull();
  await pick('Published group device');
  expect(source.groupDevices).toHaveBeenLastCalledWith(expect.objectContaining({ version: 3 }), null, undefined, expect.any(AbortSignal));
  expect(screen.getByTestId('target').textContent).toBe('dynamic-device');
});

it('ignores stale membership and shows a scoped refusal without exposing labels', async () => {
  let settle!: (value: InventoryPage<InventoryRow, string>) => void;
  const groupDevices = vi.fn<DashboardInventory['groupDevices']>()
    .mockImplementationOnce(() => new Promise((resolve) => { settle = resolve; }))
    .mockRejectedValueOnce(new GraphQLRequestError('Hidden relationship label', 403));
  render(<View source={{ ...fixture(), groupDevices }} />);
  open();
  chooseMode('End');
  await pick('Static group');
  await waitFor(() => expect(groupDevices).toHaveBeenCalledTimes(1));
  await pick('Published group');
  await screen.findByText('This view is unavailable with your access.');
  await act(async () => settle({ rows: [row('hidden', 'Hidden device')], next: null }));
  expect(screen.queryByText('Hidden device')).toBeNull();
  expect(screen.queryByText('Hidden relationship label')).toBeNull();
  expect(screen.getByTestId('target').textContent).toBe('unbound');
});
