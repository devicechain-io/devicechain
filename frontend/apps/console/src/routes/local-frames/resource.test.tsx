// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { LocalFrame } from '@/lib/api/local-frames';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => gqlMock(...args),
}));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ isAuthenticated: true, isIdentityAuthenticated: false }),
}));

import { localFrameResource } from './resource';

const FRAME: LocalFrame = {
  id: 'lf-1', token: 'race-course', name: 'Race course', description: null, revision: 2,
  latitude: 35.25, longitude: -115.75, elevationMeters: 800, yawDegrees: 0, createdAt: '2026-12-01T12:00:00Z',
};
const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const requests = () =>
  gqlMock.mock.calls.map((c) => (c[2] as { request?: Record<string, unknown> } | undefined)?.request).filter(Boolean);

afterEach(cleanup);
beforeEach(() => {
  gqlMock.mockReset();
  gqlMock.mockImplementation((service: string) =>
    Promise.resolve(service === 'user-management/settings'
      ? { tokenMasks: '{}' }
      : {
          createLocalFrame: FRAME, updateLocalFrame: FRAME,
          localFrameRevisions: [
            { revision: 2, latitude: 35.25, longitude: -115.75, elevationMeters: 800, yawDegrees: 0, createdAt: '2026-12-02T12:00:00Z' },
            { revision: 1, latitude: 35.25, longitude: -115.75, elevationMeters: 791.5, yawDegrees: 0, createdAt: '2026-12-01T12:00:00Z' },
          ],
        }));
});

it('creates a frame only from a complete placement', async () => {
  render(<>{localFrameResource.renderForm(undefined, vi.fn())}</>);
  type('Token', 'race-course');
  type('Latitude', '35.25');
  type('Longitude', '-115.75');
  const create = screen.getByRole('button', { name: 'Create local frame' }) as HTMLButtonElement;
  expect(create.disabled, 'no height yet').toBe(true);
  type('Height above the ellipsoid (m)', '800');
  fireEvent.click(create);
  await waitFor(() => expect(requests()).toHaveLength(1));
  expect(requests()[0]).toMatchObject({
    token: 'race-course', latitude: 35.25, longitude: -115.75, elevationMeters: 800, yawDegrees: 0,
  });
});

it('names only the numbers that moved', async () => {
  render(<>{localFrameResource.renderForm(FRAME, vi.fn())}</>);
  type('Heading of the y axis (degrees)', '12.5');
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
  await waitFor(() => expect(requests()).toHaveLength(1));
  expect(requests()[0]).toMatchObject({ yawDegrees: 12.5 });
  expect(requests()[0]).not.toHaveProperty('latitude');
});

it('lists every revision', async () => {
  render(<>{localFrameResource.detailTabs![0].render(FRAME, vi.fn())}</>);
  expect(await screen.findByText('791.5')).toBeTruthy();
});
