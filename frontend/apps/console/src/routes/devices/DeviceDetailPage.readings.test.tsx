// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The latest-readings table on the device page shows a text reading (a mode, a state) as its text,
// not as the placeholder for "no value": device-state holds it, and a dash would tell the operator
// the device is not reporting it. A numeric reading still shows its number, with no hover title.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock, claims, params } = vi.hoisted(() => ({
  gqlMock: vi.fn(),
  params: { token: 'dev-1' },
  claims: {
    value: { tenant: 'oem', username: 'ann', roles: [], authorities: ['*'], typ: 'access', scopeAnchors: [] as string[] },
  },
}));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => gqlMock(...args) };
});
vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>();
  return { ...actual, useNavigate: () => vi.fn(), useParams: () => ({ token: params.token }) };
});
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: claims.value }) }));
vi.mock('@/lib/updateAuthority', () => ({
  useUpdateAccess: () => ({ status: 'available', present: true, canRead: true, canWrite: false, canTrust: false }),
}));

import DeviceDetailPage from './DeviceDetailPage';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';

const DEVICE = {
  id: 'id-1',
  token: 'dev-1',
  name: 'dev-1',
  description: '',
  externalId: null,
  metadata: null,
  createdAt: '2026-08-12T12:00:00Z',
  enabled: true,
  disabledAt: null,
  deviceType: { id: 'dt-1', token: 'sensor', name: 'Sensor', icon: 'cpu', backgroundColor: '#000', foregroundColor: '#fff', borderColor: '#000' },
};

const READINGS = [
  { id: '1', name: 'mode', value: null, textValue: 'eco', occurredTime: '2026-11-01T12:00:00Z' },
  { id: '2', name: 'temp', value: 21.5, textValue: null, occurredTime: '2026-11-01T12:00:00Z' },
  { id: '3', name: 'silent', value: null, textValue: null, occurredTime: '2026-11-01T12:00:00Z' },
];

function serve() {
  gqlMock.mockImplementation((service: string, doc: unknown) => {
    if (service === 'device-management') {
      return Promise.resolve({ devicesByToken: [DEVICE], deviceTypes: { results: [], pagination: {} } });
    }
    if (service === 'device-state' && /query LatestMeasurements\(/.test(String(doc))) {
      return Promise.resolve({ latestMeasurements: READINGS });
    }
    if (service === 'device-state' && /query DroppedMeasurements/.test(String(doc))) {
      return Promise.resolve({ droppedMeasurements: [] });
    }
    return Promise.resolve({});
  });
}

afterEach(cleanup);
beforeEach(() => {
  gqlMock.mockReset();
  params.token = 'dev-1';
  claims.value = { ...claims.value, scopeAnchors: [], authorities: ['*'] };
});

// The value cell of the row whose measurement is `name`.
const valueCell = (name: string) => {
  const row = screen.getByText(name).closest('tr') as HTMLElement;
  return row.querySelectorAll('td')[1] as HTMLElement;
};

describe('the latest readings on the device page', () => {
  it('shows a text reading as its text, and a number as its number', async () => {
    serve();
    render(
      <MemoryRouter>
        <ConfirmProvider>
          <DeviceDetailPage />
        </ConfirmProvider>
      </MemoryRouter>,
    );
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Connectivity' }));
    await screen.findByText('mode');

    const mode = valueCell('mode').querySelector('span') as HTMLElement;
    expect(mode.textContent).toBe('eco');
    expect(mode.getAttribute('title')).toBe('eco');

    const temp = valueCell('temp').querySelector('span') as HTMLElement;
    expect(temp.textContent).toBe('21.5');
    expect(temp.hasAttribute('title')).toBe(false);

    // Negative control: a reading with neither still shows the placeholder.
    expect(valueCell('silent').textContent).toBe('—');
  });
});
