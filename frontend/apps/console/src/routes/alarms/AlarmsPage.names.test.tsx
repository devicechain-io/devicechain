// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The tenant alarm list names an alarm and its device the way the dashboard widget does: the
// authored alarm name and the device's name, and the key and token only when there is no name.
// Only the transport and the live feed are faked.
import '@/i18n/config';
import { cleanup, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { username: 'ann', authorities: ['*'], scopeAnchors: [] } }),
}));
vi.mock('@/lib/hooks/use-alarm-stream', () => ({ useAlarmStream: () => ({ status: 'live' }) }));

const names = vi.hoisted(() => ({ mode: 'named' as 'named' | 'unnamed' | 'failing' | 'old-service' }));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  const alarm = (token: string) => ({
    id: token, token, originatorType: 'DEVICE', originatorId: '1', originatorToken: `sensor-${token}`,
    alarmKey: `key-${token}`, metricKey: 'temperature', state: 'ACTIVE', acknowledged: false, severity: 'MAJOR',
    raisedTime: '2026-10-01T00:00:00Z', clearedTime: null, acknowledgedTime: null, acknowledgedBy: null, lastValue: 9,
  });
  return {
    ...actual,
    gql: (_service: string, doc: unknown) => {
      if (String(doc).includes('query AlarmNames')) {
        if (names.mode === 'failing') return Promise.reject(new Error('network down'));
        if (names.mode === 'old-service') {
          return Promise.reject(new actual.GraphQLRequestError('refused', 400, [{ message: 'Cannot query field "alarmName" on type "Alarm"' }]));
        }
        return Promise.resolve({
          alarmsByToken: ['a', 'b'].map((token) => ({
            token,
            alarmName: names.mode === 'named' && token === 'a' ? 'Stuck door above 8 °C' : null,
            originatorName: names.mode === 'named' && token === 'a' ? 'Cold room 1' : null,
          })),
        });
      }
      return Promise.resolve({
        alarms: { results: [alarm('a'), alarm('b')], pagination: { pageStart: 1, pageEnd: 2, totalRecords: 2 } },
      });
    },
  };
});

import AlarmsPage from './AlarmsPage';
import { resetAlarmNamesSupport } from '@/lib/api/alarms';

beforeEach(() => resetAlarmNamesSupport());
afterEach(cleanup);

const open = () =>
  render(
    <MemoryRouter>
      <AlarmsPage />
    </MemoryRouter>,
  );

describe('AlarmsPage names', () => {
  it('shows the alarm name and the device name, keeping the device link on its token', async () => {
    names.mode = 'named';
    open();
    expect(await screen.findByText('Stuck door above 8 °C')).toBeTruthy();
    const link = screen.getByRole('link', { name: 'Cold room 1' });
    expect(link.getAttribute('href')).toBe('/devices/sensor-a');
    // The row with no names keeps its key and token.
    expect(screen.getByText('key-b')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'sensor-b' })).toBeTruthy();
    expect(screen.queryByText('key-a')).toBeNull();
  });

  it.each(['unnamed', 'failing', 'old-service'] as const)('falls back to the key and the token (%s)', async (mode) => {
    names.mode = mode;
    open();
    expect(await screen.findByText('key-a')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'sensor-a' })).toBeTruthy();
    expect(screen.queryByText('Cold room 1')).toBeNull();
  });
});
