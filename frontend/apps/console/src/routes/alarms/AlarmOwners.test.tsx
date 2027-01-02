// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import { DeviceAlarmsPanel } from '@/routes/devices/DeviceAlarmsPanel';
import { downloadCsv } from '@/lib/csv';
import { formatTime } from '@/lib/utils';
import { ownerNames } from '@/lib/api/alarm-directory';
import AlarmsPage from './AlarmsPage';

const h = vi.hoisted(() => ({ gql: vi.fn(), toast: vi.fn(), authorities: ['*'] as string[] }));
vi.mock('@devicechain/client', async original => ({ ...await original<typeof import('@devicechain/client')>(), gql: h.gql }));
vi.mock('@/lib/csv', async original => ({ ...await original<typeof import('@/lib/csv')>(), downloadCsv: vi.fn() }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: h.toast }) }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: { authorities: h.authorities, scopeAnchors: [] } }) }));
let reconnect: () => void;
vi.mock('@/lib/hooks/use-alarm-stream', () => ({ useAlarmStream: (_event: unknown, reload: () => void) => {
  reconnect = reload;
  return { status: 'live' };
} }));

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
let mode: 'normal' | 'noMembers' | 'old' | 'stale' | 'lost' | 'partial' | 'denied' | 'directory' | 'unreachable';
let state: string;
let total: number;
let lookupRaised: string;
const writes = () => h.gql.mock.calls.filter(([, doc]) => String(doc).includes('mutation SetAlarmOwner'));
const reads = () => h.gql.mock.calls.filter(([, doc]) => /query Alarms\b/.test(String(doc)));
const button = (name: string) => screen.queryByRole('button', { name });
const click = async (name: string) => fireEvent.click(await screen.findByRole('button', { name }));
const show = (device = false, search = '') => render(<MemoryRouter initialEntries={[`/alarms${search}`]}>
  {device ? <DeviceAlarmsPanel deviceToken="pump" /> : <AlarmsPage />}
</MemoryRouter>);

beforeEach(() => {
  h.authorities = ['*'];
  state = 'ACTIVE';
  total = 1;
  lookupRaised = alarm.raisedTime;
  assignment = vacant;
  mode = 'normal';
  h.toast.mockClear();
  vi.mocked(downloadCsv).mockClear();
  changes.mockReset().mockResolvedValue({ results: [change], hasMore: false });
  filtered.mockReset().mockResolvedValue(page());
  h.gql.mockReset().mockImplementation(async (_service, doc, vars) => {
    switch (/(?:query|mutation)\s+(\w+)/.exec(String(doc))?.[1]) {
      case 'AlarmMaintenanceWindows': return { alarmSuppressionWindows: page() };
      case 'AlarmMaintenanceHistory': return page();
      case 'AlarmsByOwner': return filtered(vars);
      case 'AlarmOwnerHistory': return { alarmAssignmentHistory: await changes(vars) };
      case 'AlarmOwnerMembers':
        if (mode === 'directory') throw new Error('offline');
        return { alarmOwnerMembers: [{ reference: 't:1', displayName: 'Ana' }, { reference: 't:2', displayName: 'Bea' }] };
      case 'Alarms':
        return { alarms: { results: [{ ...alarm, state }], pagination: { pageStart: 1, pageEnd: 1, totalRecords: total } } };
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
        return { alarmOwnerSession: { canWrite: mode !== 'denied', canReadMembers: mode !== 'noMembers' } };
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
  expect(button('Owner · All')).toBeNull();
  expect(h.gql.mock.calls.some(([, d]) => /query (AlarmsByOwner|AlarmOwnerHistory|AlarmOwnerMembers)/.test(String(d)))).toBe(false);
  expect(button('Owner history')).toBeNull();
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

const filtered = vi.fn();
const changes = vi.fn();
const page = (results = [alarm], totalRecords = results.length) => ({
  alarms: { results, pagination: { pageStart: 1, pageEnd: results.length, totalRecords } },
});
const change = {
  cycleId: 'cycle-a', revision: '2', changedAt: '2026-01-01T01:00:00Z',
  actor: 't:2', previousOwner: 't:1', newOwner: 't:2',
};
const directoryReads = () => h.gql.mock.calls.filter(([, doc]) => String(doc).includes('query AlarmOwnerMembers'));
const filter = async (name: string) => {
  await click('Owner · All');
  await click(name);
};

it('resets the page and clears bulk selection even when the same token still matches', async () => {
  total = 2;
  show();
  await screen.findByText('Nobody');
  await click('Next');
  await waitFor(() => expect(reads()[1]?.[2].criteria.pageNumber).toBe(2));
  await screen.findByText('Nobody');
  fireEvent.click(screen.getByRole('checkbox', { name: /Select alarm overheat/ }));
  await screen.findByText('Acknowledge 1 selected');
  await filter('Mine');
  await screen.findByText('overheat');
  expect(filtered.mock.calls.map(([v]) => [v.pageNumber, v.owner])).toEqual([[1, { mine: true }]]);
  expect(button('Acknowledge 1 selected')).toBeNull();
  expect(screen.getByRole('checkbox', { name: /Select alarm overheat/ }).getAttribute('aria-checked')).toBe('false');
  fireEvent.click(screen.getByRole('checkbox', { name: /Select alarm overheat/ }));
  await screen.findByText('Acknowledge 1 selected');
  await click('Owner · Mine');
  await click('All');
  await waitFor(() => expect(reads()).toHaveLength(3));
  await screen.findByText('overheat');
  expect(button('Acknowledge 1 selected')).toBeNull();
  expect(reads()[2][2].criteria).not.toHaveProperty('owner');
});

it.each(['ordinary', 'maintenance'] as const)('keeps the owner through both CSV pages on the %s path', async path => {
  const maintenance = path === 'maintenance';
  show(false, '?severity=MAJOR&ack=false' + (maintenance ? '&maintenance=false' : ''));
  await filter('Nobody');
  await screen.findByText('overheat');
  filtered.mockImplementation(async ({ pageNumber, pageSize }) =>
    page(Array(pageNumber === 1 ? pageSize : 1).fill(alarm), pageSize + 1));
  await click('Export CSV');
  await waitFor(() => expect(downloadCsv).toHaveBeenCalledOnce());
  expect(filtered.mock.calls.map(([v]) => [v.pageNumber, v.owner, v.raisedDuringSuppression, v.severity, v.acknowledged]))
    .toEqual([1, 1, 2].map(n => [n, { nobody: true }, maintenance ? false : undefined, 'MAJOR', false]));
  expect(vi.mocked(downloadCsv).mock.calls[0][1]).not.toMatch(/Owner|Membership|t:1/);
});

it.each(['old pod', 'directory offline'])('keeps a refused filter closed with Retry on %s', async failure => {
  const message = failure === 'old pod' ? 'Field "owner" is not defined by type "AlarmSearchCriteria".' : 'alarm owner directory unavailable';
  filtered.mockRejectedValueOnce(new GraphQLRequestError(message, 200, [{ message }]));
  const maintenance = failure === 'old pod';
  show(false, maintenance ? '?maintenance=true' : '');
  await filter('Mine');
  await screen.findByText(/Couldn’t filter by owner/);
  expect(screen.queryByText('overheat')).toBeNull();
  expect(reads()).toHaveLength(maintenance ? 0 : 1);
  expect(h.gql.mock.calls.filter(([, d]) => String(d).includes('query AlarmMaintenanceHistory('))).toHaveLength(maintenance ? 1 : 0);
  await click('Retry');
  await screen.findByText('overheat');
  expect(filtered.mock.calls.map(([v]) => v.owner)).toEqual([{ mine: true }, { mine: true }]);
});

it('lets a reader filter by member through the paged picker without writing', async () => {
  h.authorities = ['alarm:read', 'member:read'];
  show();
  await filter('Choose a member…');
  fireEvent.click(await within(screen.getByRole('dialog')).findByRole('button', { name: 'Next' }));
  await click('Bea');
  await waitFor(() => expect(filtered).toHaveBeenCalledWith(expect.objectContaining({ owner: { member: 't:2' } })));
  expect(await screen.findByRole('button', { name: 'Owner · Bea' })).toBeTruthy();
  expect(writes()).toHaveLength(0);
});

it('resolves names once per reference and keeps the cursor on the original alarm across refresh', async () => {
  h.authorities = ['alarm:read', 'member:read'];
  changes.mockResolvedValueOnce({ results: [change], endCursor: 'older', hasMore: true })
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValue({ results: [{ ...change, revision: '1', previousOwner: null, newOwner: 't:1' }] });
  show();
  await click('Owner history');
  const drawer = within(await screen.findByRole('dialog'));
  await drawer.findByText('Owner changed from Ana to Bea.');
  expect(drawer.getByText(`Changed by Bea · ${formatTime(change.changedAt)}`)).toBeTruthy();
  state = 'CLEARED';
  await act(async () => reconnect());
  await waitFor(() => expect(reads()).toHaveLength(2));
  expect(directoryReads().map(([area, , vars]) => [area, vars.references.sort()])).toEqual([['user-management', ['t:1', 't:2']]]);
  await click('Load more');
  await drawer.findByText('Couldn’t load owner history.');
  await click('Retry');
  await drawer.findByText('Owner changed from Nobody to Ana.');
  expect(drawer.getAllByRole('listitem').map(x => x.textContent)).toEqual([
    expect.stringContaining('Ana to Bea'), expect.stringContaining('Nobody to Ana'),
  ]);
  expect(changes.mock.calls.map(([v]) => [v.token, v.after])).toEqual([['a', null], ['a', 'older'], ['a', 'older']]);
  expect(button('Load more')).toBeNull();
});

it('keeps a null actor and redacted owners anonymous without member:read', async () => {
  h.authorities = ['alarm:read'];
  changes.mockResolvedValue({ results: [{ ...change, actor: null, previousOwner: null, newOwner: null }] });
  show();
  await click('Owner history');
  await screen.findByText(/Changed by Someone ·/);
  expect(screen.getByText('Owner changed from a member to a member.')).toBeTruthy();
  expect(directoryReads()).toHaveLength(0);
  fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' });
  await click('Owner · All');
  expect(button('Choose a member…')).toBeNull();
  expect(button('Mine')).toBeTruthy();
});

it('keeps history on directory failure without printing membership references', async () => {
  mode = 'directory';
  show();
  await click('Owner history');
  await screen.findByText(/Changed by Someone ·/);
  expect(directoryReads()).toHaveLength(1);
  expect(screen.getByRole('dialog').textContent).not.toMatch(/t:[12]/);
});

it('limits history directory batches to 100 even when every reference differs', async () => {
  await ownerNames(Array.from({ length: 150 }, (_, i) => `t:${i}`));
  expect(directoryReads().map(([, , v]) => v.references.length)).toEqual([100, 50]);
});

it('keeps the filter available to clear when nobody matches', async () => {
  filtered.mockResolvedValue(page([]));
  show();
  await filter('Mine');
  await click('Owner · Mine');
  await click('All');
  await screen.findByText('overheat');
  expect(reads()).toHaveLength(2);
});

it('does not offer the picker after live member access is denied', async () => {
  mode = 'noMembers';
  show();
  await click('Owner · All');
  expect(button('Choose a member…')).toBeNull();
});

it('shows a null actor even with member access and looks up only non-null references', async () => {
  changes.mockResolvedValue({ results: [{ ...change, actor: null, previousOwner: null }] });
  show();
  await click('Owner history');
  await screen.findByText(/Changed by Someone ·/);
  expect(directoryReads().map(([, , v]) => v.references)).toEqual([['t:2']]);
  expect(screen.getByText('Owner changed from a member to Bea.')).toBeTruthy();
});

it('retries the selected filter after a later refresh fails, with no stale rows', async () => {
  show();
  await filter('Mine');
  await screen.findByText('overheat');
  filtered.mockRejectedValueOnce(new Error('offline'));
  await act(async () => reconnect());
  await screen.findByText(/Couldn’t filter by owner/);
  expect(screen.queryByText('overheat')).toBeNull();
  await click('Retry');
  await screen.findByText('overheat');
  expect(filtered.mock.calls.map(([v]) => v.owner)).toEqual(Array(3).fill({ mine: true }));
});

it('stops a maintenance export at a refusal on page two without downloading', async () => {
  show(false, '?maintenance=true');
  await filter('Mine');
  await screen.findByText('overheat');
  filtered.mockImplementationOnce(async ({ pageSize }) => page(Array(pageSize).fill(alarm), pageSize + 1))
    .mockRejectedValueOnce(new Error('offline'));
  await click('Export CSV');
  await screen.findByText(/Export failed/);
  expect(filtered.mock.calls.map(([v]) => v.raisedDuringSuppression)).toEqual([true, true, true]);
  expect(downloadCsv).not.toHaveBeenCalled();
  expect(reads()).toHaveLength(0);
});

it('keeps the filter and the column in place while the next rows are probed', async () => {
  filtered.mockResolvedValue(page([{ ...alarm, token: 'b' }]));
  show();
  await filter('Mine');
  await waitFor(() => expect(filtered).toHaveBeenCalled());
  await screen.findByText('overheat');
  const answer = h.gql.getMockImplementation()!;
  let finish = () => {};
  h.gql.mockImplementation((area, doc, vars) => String(doc).includes('query AlarmAssignments')
    ? new Promise(resolve => { finish = () => resolve(answer(area, doc, vars)); }) : answer(area, doc, vars));
  await click('Owner · Mine');
  await click('All');
  await waitFor(() => expect(reads()).toHaveLength(2));
  await screen.findByText('overheat');
  expect(button('Owner · All')).toBeTruthy();
  expect(screen.getByRole('columnheader', { name: /Owner/ })).toBeTruthy();
  expect(screen.queryByText('Nobody')).toBeNull();
  await act(async () => finish());
  await screen.findByText('Nobody');
});
