// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import { DeviceAlarmsPanel } from '@/routes/devices/DeviceAlarmsPanel';
import AlarmsPage from './AlarmsPage';

const h = vi.hoisted(() => ({ gql: vi.fn(), toast: vi.fn(), authorities: ['*'] as string[] }));
vi.mock('@devicechain/client', async original => ({ ...await original<typeof import('@devicechain/client')>(), gql: h.gql }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: h.toast }) }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: { authorities: h.authorities, scopeAnchors: [] } }) }));
vi.mock('@/lib/hooks/use-alarm-stream', () => ({ useAlarmStream: () => ({ status: 'live' }) }));

const vacant = {
  cycleId: 'cycle-a', revision: '9007199254740993', state: 'NOBODY', availability: 'UNKNOWN',
  mine: false, owner: null, ownerName: null,
};
const owned = { ...vacant, state: 'ASSIGNED', availability: 'AVAILABLE', owner: 't:1', ownerName: 'Ana' };
const alarm = {
  id: '1', token: 'a', originatorType: 'device', originatorToken: 'pump', alarmKey: 'overheat',
  metricKey: 'temp', state: 'ACTIVE', severity: 'MAJOR', acknowledged: false, raisedTime: '2026-01-01T00:00:00Z',
};
let assignment: Record<string, unknown> | null;
let mode: 'normal' | 'old' | 'stale' | 'lost' | 'partial' | 'denied' | 'directory' | 'unreachable';
let state: string;
let lookupRaised: string;
const writes = () => h.gql.mock.calls.filter(([, doc]) => String(doc).includes('mutation SetAlarmOwner'));
const reads = () => h.gql.mock.calls.filter(([, doc]) => /query Alarms\b/.test(String(doc)));
const button = (name: string) => screen.queryByRole('button', { name });
const click = async (name: string) => fireEvent.click(await screen.findByRole('button', { name }));
const show = (device = false) => render(<MemoryRouter>
  {device ? <DeviceAlarmsPanel deviceToken="pump" /> : <AlarmsPage />}
</MemoryRouter>);

beforeEach(() => {
  h.authorities = ['*'];
  state = 'ACTIVE';
  lookupRaised = alarm.raisedTime;
  assignment = vacant;
  mode = 'normal';
  h.toast.mockClear();
  h.gql.mockReset().mockImplementation(async (_service, doc, vars) => {
    switch (/(?:query|mutation)\s+(\w+)/.exec(String(doc))?.[1]) {
      case 'Alarms':
        return { alarms: { results: [{ ...alarm, state }], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } } };
      case 'AlarmAssignments': {
        if (mode === 'unreachable' && writes().length) throw new TypeError('offline');
        if (mode === 'old') {
          const message = 'Cannot query field "assignment" on type "Alarm".';
          throw new GraphQLRequestError(message, 200, [{ message }]);
        }
        return { alarmsByToken: [{ token: 'a', raisedTime: lookupRaised, assignment }] };
      }
      case 'AlarmOwnerAccess':
        if (mode === 'directory') throw new TypeError('offline');
        return { alarmOwnerSession: { canWrite: mode !== 'denied', canReadMembers: true } };
      case 'AlarmOwnerCandidates':
        return { alarmOwnerCandidates: vars.pageNumber === 1 ? { members: [], hasMore: true } :
          { members: [{ reference: 't:2', displayName: 'Bea', available: true }], hasMore: false } };
      case 'SetAlarmOwner':
        assignment = { ...owned, revision: '9007199254740994' };
        if (mode === 'unreachable' || mode === 'lost') throw new TypeError('offline');
        if (mode === 'stale') throw new GraphQLRequestError('stale', 200);
        if (mode === 'partial') return {};
        return { setAlarmOwner: { token: 'a' } };
      default: return {};
    }
  });
});
afterEach(cleanup);

it.each(['stale', 'lost', 'partial'] as const)('refreshes once without replay after %s', async failure => {
  mode = failure;
  show();
  await click('Take');
  expect(await screen.findByText('Ana')).toBeTruthy();
  expect(h.toast).toHaveBeenCalledWith('The owner was not changed as you asked, or the result is unknown. The list now shows the current owner.', 'error');
  expect(reads()).toHaveLength(2);
  expect(writes()).toHaveLength(1);
  expect(writes()[0][2]).toEqual({ token: 'a', cycleId: 'cycle-a', expectedRevision: vacant.revision, target: { self: true } });
});

it.each(['old', 'off'] as const)('isolates the probe when the server is %s', async server => {
  if (server === 'old') mode = 'old';
  else assignment = null;
  show();
  await screen.findByText('overheat');
  await waitFor(() => expect(h.gql.mock.calls.some(([, doc]) => String(doc).includes('query AlarmAssignments'))).toBe(true));
  for (const [, doc, vars] of reads()) {
    expect(String(doc)).not.toMatch(/assignment|owner/i);
    expect(vars.criteria).not.toHaveProperty('owner');
  }
  expect(screen.queryByText(/Owner/)).toBeNull();
  expect(button('Take')).toBeNull();
  expect(screen.queryByRole('alert')).toBeNull();
});

it('confirms the previous and next owner after an empty directory page', async () => {
  assignment = owned;
  show();
  await screen.findByText('Ana');
  expect(button('Take')).toBeNull();
  await click('Assign to…');
  await click('Next');
  await click('Bea');
  expect(writes()).toHaveLength(0);
  expect(await screen.findByText('Replace Ana with Bea?')).toBeTruthy();
  await click('Save changes');
  await waitFor(() => expect(writes()).toHaveLength(1));
  expect(writes()[0][2].target).toEqual({ member: 't:2' });
  expect(h.gql.mock.calls.filter(([, d]) => String(d).includes('query AlarmOwnerCandidates'))
    .map(([service, , variables]) => [service, variables.pageNumber])).toEqual([['user-management', 1], ['user-management', 2]]);
});

it('releases only after confirming the named owner', async () => {
  assignment = { ...owned, mine: true };
  show();
  await screen.findByText('You');
  await click('Release');
  const dialog = await screen.findByRole('dialog');
  expect(dialog.textContent).toContain('Remove Ana as owner?');
  expect(writes()).toHaveLength(0);
  fireEvent.click(within(dialog).getByRole('button', { name: 'Release' }));
  await waitFor(() => expect(writes()).toHaveLength(1));
  expect(writes()[0][2].target).toEqual({ release: true });
});

it('leaves the owner of a later raise off the row and reads the list again once', async () => {
  assignment = owned;
  lookupRaised = '2026-01-01T00:00:01Z';
  const lookups = () => h.gql.mock.calls.filter(([, doc]) => String(doc).includes('query AlarmAssignments'));
  show();
  await screen.findByText('overheat');
  await waitFor(() => expect(lookups().length).toBeGreaterThan(0));
  await act(() => new Promise(resolve => setTimeout(resolve, 100)));
  expect(button('Release')).toBeNull();
  expect(screen.queryByText('Ana')).toBeNull();
  expect(writes()).toHaveLength(0);
  expect(lookups()).toHaveLength(2);
  expect(reads()).toHaveLength(2);
});

it('offers no owner action to a reader without alarm:write', async () => {
  h.authorities = ['alarm:read', 'member:read'];
  show();
  await screen.findByText('Nobody');
  expect(button('Take')).toBeNull();
  expect(button('Assign to…')).toBeNull();
});

it('withholds names and the picker without member:read', async () => {
  h.authorities = ['alarm:read', 'alarm:write'];
  assignment = owned;
  show();
  await screen.findByText('Assigned');
  expect(screen.queryByText('Ana')).toBeNull();
  expect(button('Assign to…')).toBeNull();
  expect(button('Release')).toBeTruthy();
  await click('Release');
  await screen.findByText('Remove the current owner?');
  expect(document.body.textContent).not.toContain('Ana');
});

it('keeps the list but blocks owner actions on directory failure', async () => {
  assignment = { ...vacant, mine: null };
  show();
  await screen.findByText('Unknown');
  expect(screen.getByText('Member directory unavailable.')).toBeTruthy();
  expect(screen.getByText('overheat')).toBeTruthy();
  expect(button('Take')).toBeNull();
  expect(button('Assign to…')).toBeNull();
});

it('cleared rows have no assignment or owner controls', async () => {
  state = 'CLEARED';
  show();
  await screen.findByText('overheat');
  expect(screen.queryByText(/Owner/)).toBeNull();
  expect(button('Take')).toBeNull();
  expect(h.gql.mock.calls.some(([, d]) => String(d).includes('assignment'))).toBe(false);
});

it('links the unavailable device owner to Alarms', async () => {
  assignment = { ...owned, ownerName: null, availability: 'UNAVAILABLE' };
  show(true);
  const link = await screen.findByRole('link', { name: /Owner.*Unavailable/ });
  expect(link.getAttribute('href')).toBe('/alarms');
  expect(button('Release')).toBeNull();
});

it('honours a revoked live write grant', async () => {
  mode = 'denied';
  assignment = owned;
  show();
  await screen.findByText('Ana');
  expect(button('Release')).toBeNull();
  expect(button('Assign to…')).toBeNull();
});

it('fails closed if access lookup fails after a healthy assignment probe', async () => {
  mode = 'directory';
  show();
  await screen.findByText('Member directory unavailable.');
  expect(button('Take')).toBeNull();
  expect(screen.getByText('overheat')).toBeTruthy();
});

it('does not claim a refresh or reuse the displayed revision after a failed read', async () => {
  mode = 'unreachable';
  show();
  await click('Take');
  await waitFor(() => expect(h.toast).toHaveBeenCalledWith(expect.stringContaining('refresh'), 'error'));
  expect(button('Take')).toBeNull();
  expect(writes()).toHaveLength(1);
  expect(reads()).toHaveLength(2);
});

it('omits the owner label and actions on a legacy device panel', async () => {
  mode = 'old';
  show(true);
  await screen.findByText('overheat');
  await waitFor(() => expect(h.gql.mock.calls.some(([, d]) => String(d).includes('query AlarmAssignments'))).toBe(true));
  expect(screen.queryByRole('link', { name: /Owner/ })).toBeNull();
  expect(String(reads()[0][1])).not.toContain('assignment');
});

it('writes the membership reference directly on an unowned alarm', async () => {
  show();
  await click('Assign to…');
  await click('Next');
  await click('Bea');
  await waitFor(() => expect(writes()).toHaveLength(1));
  expect(writes()[0][2].target).toEqual({ member: 't:2' });
  expect(await screen.findByText('Ana')).toBeTruthy();
  expect(button('Take')).toBeNull();
  expect(h.toast).not.toHaveBeenCalled();
});
