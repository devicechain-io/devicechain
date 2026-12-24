// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom';
import { GraphQLRequestError } from '@devicechain/client';
import { afterEach, expect, it, vi } from 'vitest';
import { commandAnchor, DeviceCommandsPanel } from './DeviceCommandsPanel';

const { gqlMock, submit } = vi.hoisted(() => ({ gqlMock: vi.fn(), submit: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(),
  gql: (...args: unknown[]) => gqlMock(...args),
}));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: vi.fn() }) }));
vi.mock('./HeldWhileDisabledNotice', () => ({ HeldWhileDisabledNotice: () => null }));

const original = {
  id: '42', token: 'old', deviceToken: 'valve-1', name: 'close valve',
  status: 'FAILED', outcome: 'NOT_DELIVERED', queuedTime: '2026-08-12T12:00:00Z',
};
const created = { ...original, id: '43', token: 'new', name: 'replacement close', status: 'QUEUED', outcome: null };
const action = 'Reissue to the current unit';

function serve({ eligible = true, outcome = original.outcome, status = original.status, onlyNew = false }: {
  eligible?: boolean | null; outcome?: string | null; status?: string; onlyNew?: boolean;
} = {}) {
  submit.mockReset().mockResolvedValue({ reissueCommand: { command: created, rejection: null } });
  gqlMock.mockReset().mockImplementation((service: string, doc: unknown, vars: { ids?: string[] }) => {
    const document = String(doc);
    if (document.includes('mutation ReissueCommand')) return submit(vars);
    if (document.includes('query CommandReissueDetails')) {
      return { commandsById: [vars.ids?.[0] === created.id
        ? { canReissue: false, reissuedFromId: original.id }
        : { canReissue: eligible, reissuedFromId: null }] };
    }
    if (document.includes('query CommandById')) return { commandsById: [original] };
    if (document.includes('query CommandByToken')) return { commandsByToken: [created] };
    if (service === 'command-delivery') {
      return { commands: { results: onlyNew ? [created] : [{ ...original, outcome, status }] } };
    }
    return { deviceCommandVocabulary: { constrained: false, commands: [] } };
  });
}

function Panel({ canIssue }: { canIssue: boolean }) {
  const { hash } = useLocation();
  const navigate = useNavigate();
  return <DeviceCommandsPanel deviceToken="valve-1" deviceName="West valve" canIssue={canIssue} canCancel={false}
    anchorToken={commandAnchor(hash)} anchorId={commandAnchor(hash, '#commandId-')}
    onSelectCommand={(token) => navigate(`?tab=commands#command-${token}`)} />;
}

function show({ hash = '#command-old', canIssue = true } = {}) {
  render(<MemoryRouter initialEntries={[`/devices/valve-1?tab=commands${hash}`]}>
    <Panel canIssue={canIssue} />
  </MemoryRouter>);
}

async function open() {
  fireEvent.click(await screen.findByRole('button', { name: action }));
  return within(screen.getByRole('dialog'));
}

const detailReads = () => gqlMock.mock.calls.filter(([, doc]) => String(doc).includes('query CommandReissueDetails'));
const confirm = (dialog: ReturnType<typeof within>) => dialog.getByRole('button', { name: 'Reissue command' }) as HTMLButtonElement;

afterEach(cleanup);

it.each([false, null])('hides the action when canReissue is %s', async (eligible) => {
  serve({ eligible });
  show();
  await waitFor(() => expect(detailReads()).toHaveLength(1));
  expect(screen.queryByRole('button', { name: action })).toBeNull();
});

it('hides the action without command:write', async () => {
  serve();
  show({ canIssue: false });
  await waitFor(() => expect(detailReads()).toHaveLength(1));
  expect(screen.queryByRole('button', { name: action })).toBeNull();
  expect(detailReads()[0][2]).toEqual({ ids: [original.id], checkEligibility: false });
});

it('hides the action for an unfinished command', async () => {
  serve({ status: 'QUEUED' });
  show();
  await waitFor(() => expect(detailReads()).toHaveLength(1));
  expect(screen.queryByRole('button', { name: action })).toBeNull();
});

it('reads eligibility for the selected command only', async () => {
  serve();
  show({ hash: '' });
  const name = await screen.findByRole('button', { name: original.name });
  expect(gqlMock.mock.calls.every(([, doc]) => !String(doc).includes('canReissue'))).toBe(true);
  fireEvent.click(name);
  await screen.findByRole('button', { name: action });
  expect(detailReads().map(([, , vars]) => vars)).toEqual([{ ids: [original.id], checkEligibility: true }]);
});

it.each(['UNKNOWN', null])('requires acknowledgement for outcome %s', async (outcome) => {
  serve({ outcome });
  show();
  const dialog = await open();
  expect(dialog.getByText(/close valve.*West valve.*original stays unchanged/)).toBeTruthy();
  expect(confirm(dialog).disabled).toBe(true);
  fireEvent.click(confirm(dialog));
  expect(submit).not.toHaveBeenCalled();
  fireEvent.click(dialog.getByRole('checkbox', { name: /may already have run/ }));
  fireEvent.click(confirm(dialog));
  await dialog.findByRole('link', { name: 'Open new command' });
  expect(submit).toHaveBeenCalledWith({ of: original.id, token: expect.any(String), includeUnknown: true });
});

it('keeps one token across double clicks and a retry after a lost response', async () => {
  serve();
  submit.mockRejectedValueOnce(new Error('connection lost'));
  show();
  const dialog = await open();
  act(() => { confirm(dialog).click(); confirm(dialog).click(); });
  await dialog.findByRole('alert');
  expect(submit).toHaveBeenCalledTimes(1);
  fireEvent.click(confirm(dialog));
  const link = await dialog.findByRole('link', { name: 'Open new command' });
  const request = { of: original.id, token: expect.any(String) };
  expect(submit.mock.calls).toEqual([[request], [submit.mock.calls[0][0]]]);
  expect(link.getAttribute('href')).toBe('/devices/valve-1?tab=commands#command-new');
  fireEvent.click(link);
  await screen.findByText(created.name);
});

it('uses a fresh token when the dialog is opened again', async () => {
  serve();
  submit.mockRejectedValueOnce(new Error('connection lost'));
  show();
  const dialog = await open();
  fireEvent.click(confirm(dialog));
  await dialog.findByRole('alert');
  fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }));
  const reopened = await open();
  fireEvent.click(confirm(reopened));
  await reopened.findByRole('link', { name: 'Open new command' });
  expect(submit.mock.calls[1][0].token).not.toBe(submit.mock.calls[0][0].token);
});

it('shows the rejection reason in plain words', async () => {
  serve();
  submit.mockResolvedValue({ reissueCommand: {
    command: null, rejection: { code: 'RETRY_NOT_ELIGIBLE', reason: 'The command did not target a retired unit.' },
  } });
  show();
  const dialog = await open();
  fireEvent.click(confirm(dialog));
  expect((await dialog.findByRole('alert')).textContent).toBe('The command did not target a retired unit.');
});

it('links a reissued command to the original, even off the history page', async () => {
  serve({ onlyNew: true });
  show({ hash: '#command-new', canIssue: false });
  fireEvent.click(await screen.findByRole('link', { name: 'View original command' }));
  await screen.findByText(original.name);
  expect(gqlMock.mock.calls.find(([, doc]) => String(doc).includes('query CommandById'))?.[2])
    .toEqual({ ids: [original.id] });
});

it.each(['canReissue', 'reissuedFromId'])('keeps history, deep links and the page working when an older pod does not serve %s', async (field) => {
  serve();
  const refused = new GraphQLRequestError(`Cannot query field "${field}" on type "Command"`, 200,
    [{ message: `Cannot query field "${field}" on type "Command"` }]);
  const normal = gqlMock.getMockImplementation()!;
  gqlMock.mockImplementation((service: string, doc: unknown, vars: { ids?: string[] }) => {
    if (String(doc).includes('query CommandReissueDetails')) return Promise.reject(refused);
    return normal(service, doc, vars);
  });
  show();
  expect(await screen.findByText(original.name)).toBeTruthy();
  await waitFor(() => expect(detailReads()).toHaveLength(1));
  expect(screen.queryByRole('button', { name: action })).toBeNull();
  expect(screen.queryByRole('alert')).toBeNull();
  expect(screen.queryByRole('link', { name: 'View original command' })).toBeNull();
  expect(submit).not.toHaveBeenCalled();
});

it('still reports an unrelated failure of the details query as a failure', async () => {
  serve();
  const normal = gqlMock.getMockImplementation()!;
  gqlMock.mockImplementation((service: string, doc: unknown, vars: { ids?: string[] }) => {
    if (String(doc).includes('query CommandReissueDetails')) return Promise.reject(new Error('boom'));
    return normal(service, doc, vars);
  });
  show();
  await waitFor(() => expect(detailReads()).toHaveLength(1));
  expect(screen.queryByRole('button', { name: action })).toBeNull();
});
