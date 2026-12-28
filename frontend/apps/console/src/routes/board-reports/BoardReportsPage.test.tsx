// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The board report list over a faked transport: what each member is offered, and what each action sends.

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within, type BoundFunctions, type queries } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({
  gql: vi.fn(),
  toast: vi.fn(),
  confirm: vi.fn(),
  claims: { username: 'ana@acme.example', authorities: [] as string[], scopeAnchors: [] as string[] },
}));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => h.gql(...args),
}));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims, isAuthenticated: true }) }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: h.toast }) }));
vi.mock('@/components/ui/confirm-dialog', () => ({ useConfirm: () => h.confirm }));
vi.mock('@/lib/token-masks', () => ({ getTokenMasks: async () => ({}) }));

import { GraphQLRequestError } from '@devicechain/client';
import type { BoardReport } from '@/lib/api/board-reports';
import BoardReportsPage from './BoardReportsPage';

const OWNER = 'ana@acme.example';
const OTHER = 'ben@acme.example';
const DAY = 24 * 60 * 60 * 1000;

function report(over: Partial<BoardReport> = {}): BoardReport {
  return {
    token: 'weekly', name: 'Weekly plant', updatedAt: '2026-12-20T10:00:00Z', dashboardToken: 'plant', channelToken: 'mail',
    owner: OWNER, permissionExpiresAt: new Date(Date.now() + 90 * DAY).toISOString(),
    recipients: [{ email: OWNER, stopped: false }, { email: OTHER, stopped: false }],
    cron: '0 7 * * 1', timeZone: 'Europe/Madrid', windowDays: 7, nextSendAt: '2026-12-28T06:00:00Z',
    pausedAt: null, pauseReason: null, canManage: true, ...over,
  };
}

const page = (results: unknown[]) => ({ results, pagination: { pageStart: 1, pageEnd: results.length, totalRecords: results.length } });
const member = (email: string, over = {}) => ({ email, enabled: true, invitationPending: false, scope: [], roles: [], ...over });

/** Requests by operation name, with their variables. */
let sent: { operation: string; variables: Record<string, any> }[];
let reports: BoardReport[];
let enabled: boolean;
let answers: Record<string, unknown>;

beforeEach(() => {
  h.claims = { username: OWNER, authorities: ['*'], scopeAnchors: [] };
  h.toast.mockReset();
  h.confirm.mockReset().mockResolvedValue(true);
  sent = [];
  reports = [report()];
  enabled = true;
  answers = {};
  h.gql.mockReset().mockImplementation(async (_area: string, document: unknown, variables: Record<string, any>) => {
    const operation = /(?:query|mutation) (\w+)/.exec(String(document))![1];
    sent.push({ operation, variables });
    if (operation in answers) return answers[operation];
    switch (operation) {
      case 'BoardReports': return { boardReports: { enabled, ...page(reports) } };
      case 'Dashboards': return { dashboards: page([
        { token: 'plant', name: 'Plant', publishedVersion: 3 }, { token: 'draft', name: 'Draft board', publishedVersion: null },
      ]) };
      case 'NotificationChannelRegistry': return { notificationChannels: page([
        { token: 'mail', name: 'Mail', channelType: 'smtp', enabled: true },
        { token: 'mail-off', name: 'Old mail', channelType: 'smtp', enabled: false },
        { token: 'chat', name: 'Chat', channelType: 'slack', enabled: true },
      ]) };
      case 'Members': return { members: page([
        member(OWNER), member(OTHER), member('limited@acme.example', { scope: [{ kind: 'customer', token: 'c1' }] }),
        member('off@acme.example', { enabled: false }), member('invited@acme.example', { invitationPending: true }),
      ]) };
      case 'DeleteBoardReport': return { deleteBoardReport: true };
      default: return {};
    }
  });
});

afterEach(cleanup);

const show = () => render(<MemoryRouter><BoardReportsPage /></MemoryRouter>);
const of = (operation: string) => sent.filter((request) => request.operation === operation).map(({ variables }) => variables);

async function menuOf(name: string): Promise<BoundFunctions<typeof queries>> {
  const trigger = await screen.findByRole('button', { name: `Actions for ${name}` });
  fireEvent.keyDown(trigger, { key: 'Enter' });
  return within(await screen.findByRole('menu'));
}
const itemsOf = (menu: BoundFunctions<typeof queries>) => menu.getAllByRole('menuitem').map((item) => item.textContent);

it('shows each report with its schedule, next sending and state', async () => {
  reports = [
    report(),
    report({ token: 'p', name: 'Held', pausedAt: '2026-12-20T10:00:00Z', pauseReason: 'ADMINISTRATOR', nextSendAt: null, cron: '30 18 * * *' }),
    report({ token: 'e', name: 'Lapsed', permissionExpiresAt: '2026-01-01T00:00:00Z', cron: '0 6 5 * *' }),
    report({ token: 's', name: 'Soon', permissionExpiresAt: new Date(Date.now() + 3 * DAY).toISOString(), cron: '0 7 1 1,4 *' }),
  ];
  show();
  const row = async (name: string) => within((await screen.findByText(name)).closest('tr')!);
  const weekly = await row('Weekly plant');
  weekly.getByText('Monday at 07:00 (Europe/Madrid)');
  weekly.getByText('Active');
  const held = await row('Held');
  held.getByText('Every day at 18:30 (Europe/Madrid)');
  held.getByText('Paused by an administrator');
  held.getByText('—');
  const lapsed = await row('Lapsed');
  lapsed.getByText('Day 5 of the month at 06:00 (Europe/Madrid)');
  lapsed.getByText('Must be saved again');
  const soon = await row('Soon');
  soon.getByText('0 7 1 1,4 * (Europe/Madrid)');
  soon.getByText(/^Save again by/);
});

it('offers a recipient only what concerns themselves', async () => {
  h.claims = { ...h.claims, username: OTHER, authorities: ['dashboard:read'] };
  reports = [report({ canManage: false, channelToken: null, recipients: [{ email: OTHER, stopped: false }] })];
  show();
  expect(itemsOf(await menuOf('Weekly plant'))).toEqual(['Stop sending it to me']);
  expect(screen.queryByRole('button', { name: 'New report', hidden: true })).toBeNull();
  expect(screen.queryByRole('button', { name: /^Weekly plant/, hidden: true })).toBeNull();
  fireEvent.click(screen.getByRole('menuitem'));
  await waitFor(() => expect(of('SetBoardReportDelivery')).toEqual([{ token: 'weekly', receive: false }]));
});

it('does not open a report for a member who may write reports but not manage this one', async () => {
  h.claims = { ...h.claims, username: OTHER, authorities: ['dashboard:read', 'report:write'] };
  reports = [report({ canManage: false, channelToken: null, recipients: [{ email: OTHER, stopped: false }] })];
  show();
  expect(itemsOf(await menuOf('Weekly plant'))).toEqual(['Stop sending it to me']);
  expect(screen.queryByRole('button', { name: /^Weekly plant/, hidden: true })).toBeNull();
});

it('lets a recipient who stopped a report receive it again', async () => {
  reports = [report({ recipients: [{ email: OWNER.toUpperCase(), stopped: true }] })];
  show();
  await screen.findByText('Stopped for you');
  fireEvent.click((await menuOf('Weekly plant')).getByText('Send it to me again'));
  await waitFor(() => expect(of('SetBoardReportDelivery')).toEqual([{ token: 'weekly', receive: true }]));
});

it('offers an administrator everything but a test of somebody else’s report', async () => {
  reports = [report({ owner: OTHER, recipients: [{ email: OTHER, stopped: false }] })];
  show();
  expect(itemsOf(await menuOf('Weekly plant'))).toEqual(['History', 'Pause for everybody', 'Delete']);
});

it('lets an owner who lost report:write still pause and delete, and nothing more', async () => {
  h.claims = { ...h.claims, authorities: ['dashboard:read'] };
  show();
  expect(itemsOf(await menuOf('Weekly plant'))).toEqual(['History', 'Stop sending it to me', 'Pause for everybody', 'Delete']);
  fireEvent.click(screen.getByText('Pause for everybody'));
  await waitFor(() => expect(of('PauseBoardReport')).toEqual([{ token: 'weekly' }]));
});

it('says when the operator has not enabled reports, and offers no new one', async () => {
  enabled = false;
  show();
  await screen.findByText(/has not enabled board reports/);
  expect(screen.queryByRole('button', { name: 'New report' })).toBeNull();
  expect(itemsOf(await menuOf('Weekly plant'))).toEqual(['History', 'Stop sending it to me', 'Pause for everybody', 'Delete']);
});

it('says that the platform is being upgraded when an older service answers', async () => {
  const refusal = 'Cannot query field "boardReports" on type "Query".';
  h.gql.mockRejectedValue(new GraphQLRequestError(refusal, 200, [{ message: refusal }]));
  show();
  await screen.findByText(/still being upgraded/);
  expect(screen.queryByRole('button')).toBeNull(); // nothing is offered that such a service refuses
});

it('deletes only after the question was answered with yes', async () => {
  h.confirm.mockResolvedValueOnce(false);
  show();
  fireEvent.click((await menuOf('Weekly plant')).getByText('Delete'));
  await waitFor(() => expect(h.confirm).toHaveBeenCalledTimes(1));
  expect(of('DeleteBoardReport')).toEqual([]);
  fireEvent.click((await menuOf('Weekly plant')).getByText('Delete'));
  await waitFor(() => expect(of('DeleteBoardReport')).toEqual([{ token: 'weekly' }]));
});

it('names the people a test shows would get nothing', async () => {
  answers.TestBoardReport = { testBoardReport: { sentTo: OWNER, withheld: [OTHER] } };
  show();
  fireEvent.click((await menuOf('Weekly plant')).getByText('Send me a test'));
  await waitFor(() => expect(h.toast).toHaveBeenCalledWith(expect.stringContaining(OTHER), 'info'));
  expect(h.toast).toHaveBeenCalledWith(`The test was sent to ${OWNER}.`);
});

it('shows what became of each sending, and a value it does not know as it is', async () => {
  answers.BoardReportRuns = { boardReportRuns: page([
    { scheduledFor: '2026-12-21T06:00:00Z', status: 'PARTIAL', reason: null, attempts: 4, nextAttemptAt: null, deliveries: [
      { email: OWNER, status: 'SENT', reason: null }, { email: OTHER, status: 'FAILED', reason: 'MAIL_NOT_ACCEPTED' },
    ] },
    { scheduledFor: '2026-12-14T06:00:00Z', status: 'PENDING', reason: 'NEW_REASON', attempts: 1, nextAttemptAt: '2026-12-14T06:05:00Z', deliveries: [] },
  ]) };
  show();
  fireEvent.click((await menuOf('Weekly plant')).getByText('History'));
  await screen.findByText('Partly sent');
  screen.getByText('Failed · The mail channel or its server refused it.');
  screen.getByText('NEW_REASON');
  screen.getByText(/^Next attempt/);
  expect(of('BoardReportRuns')).toEqual([{ criteria: { reportToken: 'weekly', pageNumber: 1, pageSize: 10 } }]);
});

it('replaces a report as it was read, without touching what was not changed', async () => {
  show();
  fireEvent.click(await screen.findByRole('button', { name: /^Weekly plant/ }));
  fireEvent.change(await screen.findByLabelText('Name'), { target: { value: 'Renamed' } });
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
  await waitFor(() => expect(of('SaveBoardReport')).toHaveLength(1));
  expect(of('SaveBoardReport')[0].request).toEqual({
    token: 'weekly', expectedUpdatedAt: '2026-12-20T10:00:00Z', name: 'Renamed', dashboardToken: 'plant', channelToken: 'mail',
    recipients: [OWNER, OTHER], cron: '0 7 * * 1', timeZone: 'Europe/Madrid', windowDays: 7,
  });
});

it('warns that saving takes the report over, and starts a paused one again', async () => {
  reports = [report({ owner: OTHER, pausedAt: '2026-12-20T10:00:00Z', pauseReason: 'OWNER' })];
  show();
  fireEvent.click((await menuOf('Weekly plant')).getByText('Resume…'));
  await screen.findByText(/Saving it makes you the owner/);
  screen.getByText(/Saving it starts it again/);
});

/** The values offered by the field with the id, read from its open list. */
async function optionsOf(id: string) {
  fireEvent.click(document.getElementById(id)!);
  await waitFor(() => expect(document.querySelector('[data-shot="combobox-option"]')).not.toBeNull());
  const values = [...document.querySelectorAll('[data-shot="combobox-option"]')].map((option) => option.getAttribute('data-shot-value'));
  fireEvent.click(document.getElementById(id)!);
  await waitFor(() => expect(document.querySelector('[data-shot="combobox-option"]')).toBeNull());
  return values;
}

it('offers only published dashboards, enabled mail channels and members who may receive it', async () => {
  show();
  fireEvent.click(await screen.findByRole('button', { name: /New report/ }));
  await waitFor(() => expect(of('Members')).toHaveLength(1));
  expect(await optionsOf('br-dashboard')).toEqual(['plant']);
  expect(await optionsOf('br-channel')).toEqual(['mail']);
  expect(await optionsOf('br-recipients')).toEqual([OWNER, OTHER]);
});

it('sets the period that fits the schedule', async () => {
  show();
  fireEvent.click(await screen.findByRole('button', { name: /^Weekly plant/ }));
  fireEvent.click(await screen.findByRole('radio', { name: 'Monthly' }));
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
  await waitFor(() => expect(of('SaveBoardReport')).toHaveLength(1));
  expect(of('SaveBoardReport')[0].request).toMatchObject({ cron: '0 7 1 * *', windowDays: 31 });
});

it('asks for neither channels nor members when the role may not list them', async () => {
  h.claims = { ...h.claims, authorities: ['dashboard:read', 'report:write'] };
  show();
  fireEvent.click(await screen.findByRole('button', { name: /New report/ }));
  await screen.findByText(/you can only send the report to yourself/);
  fireEvent.change(screen.getByLabelText('Mail channel'), { target: { value: 'mail' } });
  expect(of('NotificationChannelRegistry')).toEqual([]);
  expect(of('Members')).toEqual([]);
});
