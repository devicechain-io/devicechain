// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';

const getDeviceNames = vi.hoisted(() => vi.fn());
vi.mock('@/lib/api/device-management', () => ({ getDeviceNames }));
vi.mock('@/lib/api/relationships', () => ({
  listAssignedDevices: async () => ({
    results: [{ source: { token: 'd-1' } }, { source: { token: 'd-2' } }],
    pagination: { pageStart: 1, pageEnd: 2, totalRecords: 2 },
  }),
}));

import { AssignedDevices } from './AssignedDevices';

afterEach(cleanup);
const show = () => render(<MemoryRouter><AssignedDevices type="asset" token="a" /></MemoryRouter>);

it('shows the devices by name, with the ID under a name', async () => {
  getDeviceNames.mockResolvedValue([{ token: 'd-1', name: 'Pump' }, { token: 'd-2', name: null }]);
  show();
  expect((await screen.findByRole('link', { name: 'Pump d-1' })).getAttribute('href')).toBe('/devices/d-1');
  expect(screen.getByText('d-1')).toBeTruthy();
  expect(screen.getByRole('link', { name: 'd-2' })).toBeTruthy();
});

it('opens the device from anywhere in its row', async () => {
  getDeviceNames.mockResolvedValue([{ token: 'd-1', name: 'Pump' }]);
  render(
    <MemoryRouter>
      <Routes>
        <Route path="/" element={<AssignedDevices type="asset" token="a" />} />
        <Route path="/devices/:token" element={<p>device page</p>} />
      </Routes>
    </MemoryRouter>,
  );
  fireEvent.click(await screen.findByText('d-1'));
  expect(screen.getByText('device page')).toBeTruthy();
});

it('falls back to the IDs when the names cannot be read', async () => {
  getDeviceNames.mockRejectedValue(new Error('no'));
  show();
  expect(await screen.findByRole('link', { name: 'd-1' })).toBeTruthy();
});
