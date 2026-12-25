// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import '@/i18n/lazy/deviceProfiles';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

const fences = vi.hoisted(() => ({ results: [] as { token: string; name: string | null; kind: string }[] }));
vi.mock('@/lib/api/geofences', () => ({ listGeoFences: async () => ({ results: fences.results }) }));

import { GateFields } from './GateFields';

afterEach(cleanup);

const show = (gate: string, setGate = vi.fn()) => {
  render(<GateFields gate={gate} setGate={setGate} direction="forward" setDirection={vi.fn()} gap="300ms" setGap={vi.fn()} />);
  return setGate;
};

it('offers box geofences only', async () => {
  fences.results = [{ token: 'start', name: 'Start gate', kind: 'BOX_3D' }, { token: 'yard', name: 'Yard', kind: 'POLYGON_2D' }];
  const setGate = show('');
  await screen.findByText('The box geofence the device passes through.');
  fireEvent.click(screen.getByLabelText('Gate'));
  fireEvent.click(await screen.findByText('Start gate'));
  expect(setGate).toHaveBeenCalledWith('start');
  expect(screen.queryByText('Yard')).toBeNull();
});

it('says so when there is no gate, and still shows a stored one', async () => {
  fences.results = [];
  show('gone');
  await screen.findByText(/There is no box geofence yet/);
  expect(screen.getByText('gone')).toBeTruthy();
});
