// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { formatDateTime } from '@/lib/format';
import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { ToastProvider } from '@/components/ui/toast';
import ParquetExportPage from './ParquetExportPage';

const h = vi.hoisted(() => ({ gql: vi.fn(), authorities: ['event:export'], scoped: false, agent: false }));
vi.mock('@devicechain/client', async (original) => ({
  ...await original<typeof import('@devicechain/client')>(), gql: h.gql,
}));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: { typ: 'access', authorities: h.authorities,
  scopeAnchors: h.scoped ? ['customer:west'] : [], agentOrigin: h.agent } }) }));

const target = { endpoint: 'https://store.example', region: 'west', bucket: 'data' };
const ready = { ...target, credentialConfigured: true, tested: true };
const expected = 'reviewed';
const snapshot = { expected, available: true, state: 'NONE', target: ready, runs: { nodes: [], nextCursor: null } };
const read = (changes = {}) => ({ parquetExport: { ...snapshot, ...changes } });
const t = (key: string) => i18n.t('parquet:' + key);
const button = (key: string) => screen.getByRole('button', { name: t(key) });

function show(changes = {}) {
  h.gql.mockResolvedValue(read(changes));
  render(<ToastProvider><ConfirmProvider><ParquetExportPage /></ConfirmProvider></ToastProvider>);
}

beforeEach(async () => {
  h.gql.mockReset();
  h.authorities = ['event:export'];
  h.scoped = h.agent = false;
  await i18n.changeLanguage('en');
});
afterEach(cleanup);

it('makes no request without event:export', async () => {
  h.authorities = ['event:read'];
  show();
  await screen.findByText(t('unavailable'));
  expect(h.gql).not.toHaveBeenCalled();
});

it.each(['scoped', 'agent'] as const)('rejects a %s caller even with the grant', async kind => {
  h[kind] = true;
  show();
  await screen.findByText(t('unavailable'));
  expect(h.gql).not.toHaveBeenCalled();
});

it('hides the controls when the switch is off', async () => {
  show({ available: false });
  await screen.findByText(t('unavailable'));
  expect(screen.queryByLabelText(t('endpoint'))).toBeNull();
});

it('offers no actions on an older server', async () => {
  h.gql.mockRejectedValueOnce(new GraphQLRequestError('skew', 200, [
    { message: 'Cannot query field "parquetExport" on type "Query".' },
  ]));
  show();
  await screen.findByText(i18n.t('common:availableAfterUpgrade'));
  expect(screen.queryByLabelText(t('endpoint'))).toBeNull();
});

it('reloads when a mutation reply is incomplete', async () => {
  show({ state: 'ACTIVE' });
  const pause = await screen.findByRole('button', { name: t('PAUSE') });
  h.gql.mockResolvedValueOnce({});
  fireEvent.click(pause);
  await screen.findByText(t('changed'));
  await screen.findByText(t('ACTIVE'));
  expect(h.gql).toHaveBeenCalledTimes(3);
});

it.each([
  ['NONE', 'ENABLE', 'HOURLY'], ['CLOSED', 'ENABLE', 'DAILY'],
  ['ACTIVE', 'PAUSE'], ['ACTIVE', 'STOP'], ['PAUSED', 'RESUME'], ['PAUSED', 'STOP'],
  ['RESTORE_HOLD', 'ABANDON'], ['DRAINING', ''],
])('offers only valid actions in %s and sends %s', async (state, action, schedule?: string) => {
  show({ state });
  await screen.findByText(t(state));
  for (const name of ['ENABLE', 'PAUSE', 'RESUME', 'STOP', 'ABANDON']) {
    const allowed: Record<string, string[]> = { NONE: ['ENABLE'], CLOSED: ['ENABLE'], ACTIVE: ['PAUSE', 'STOP'],
      PAUSED: ['RESUME', 'STOP'], RESTORE_HOLD: ['ABANDON'], DRAINING: [] };
    expect(!!screen.queryByRole('button', { name: t(name) })).toBe(allowed[state].includes(name));
  }
  if (!action) return;
  if (schedule === 'DAILY') fireEvent.click(screen.getByRole('radio', { name: t('DAILY') }));
  h.gql.mockResolvedValueOnce({ setParquetExport: { expected: 'new' } });
  fireEvent.click(button(action));
  if (action === 'STOP' || action === 'ABANDON') {
    const dialog = await screen.findByRole('dialog');
    expect(h.gql).toHaveBeenCalledTimes(1);
    if (action === 'ABANDON') expect(dialog.textContent).toContain(t('abandonWarning'));
    fireEvent.click(within(dialog).getByRole('button', { name: t(action) }));
  }
  await waitFor(() => expect(h.gql).toHaveBeenCalledTimes(3));
  expect(h.gql.mock.calls[1][2]).toEqual({ expected, action, ...(schedule && { schedule }) });
});

it.each(['ACTIVE', 'PAUSED', 'DRAINING'])('offers a held run in %s only another try or giving up', async state => {
  show({ state, holdReason: 'CONFLICT' });
  await screen.findByText(t('held'));
  for (const name of ['PAUSE', 'RESUME', 'STOP']) expect(screen.queryByRole('button', { name: t(name) })).toBeNull();
  expect(button('ABANDON')).toBeTruthy();
  h.gql.mockResolvedValueOnce({ setParquetExport: { expected: 'new' } });
  fireEvent.click(button('retry'));
  await waitFor(() => expect(h.gql).toHaveBeenCalledTimes(3));
  expect(h.gql.mock.calls[1][2]).toEqual({ expected, action: 'RESUME' });
});

it.each([true, false])('sends both key parts and clears them after save (success %s)', async success => {
  show();
  await screen.findByText(t('NONE'));
  const id = screen.getByLabelText(t('accessKeyId')) as HTMLInputElement;
  const secret = screen.getByLabelText(t('secretAccessKey')) as HTMLInputElement;
  expect([id.value, secret.value]).toEqual(['', '']);
  expect(screen.getByText(t('configured'))).toBeTruthy();
  fireEvent.change(id, { target: { value: 'example-id' } });
  expect((button('save') as HTMLButtonElement).disabled).toBe(true);
  fireEvent.change(secret, { target: { value: 'example-secret' } });
  if (success) h.gql.mockResolvedValueOnce({ saveParquetDestination: { expected: 'new' } });
  else h.gql.mockRejectedValueOnce(new Error('example-secret'));
  fireEvent.click(button('save'));
  expect([id.value, secret.value]).toEqual(['', '']);
  await waitFor(() => expect(h.gql).toHaveBeenCalledTimes(3));
  expect(h.gql.mock.calls[1][2]).toEqual({ expected, target,
    credential: { accessKeyId: 'example-id', secretAccessKey: 'example-secret' } });
  for (const key of ['accessKeyId', 'secretAccessKey']) {
    expect((await screen.findByLabelText(t(key)) as HTMLInputElement).value).toBe('');
  }
  expect(document.body.textContent).not.toContain('example-secret');
});

it.each(['OK', 'OVERWRITE', 'MISMATCH', 'MISSING', 'FAILED'])('explains %s for the saved destination', async result => {
  show({ target: { ...ready, tested: false } });
  await screen.findByText(t('NONE'));
  expect(screen.queryByRole('button', { name: t('ENABLE') })).toBeNull();
  h.gql.mockResolvedValueOnce({ testParquetDestination: { result } });
  fireEvent.click(button('test'));
  await screen.findByText(t(result));
  expect(h.gql.mock.calls[1][2]).toEqual({ expected });
});

it.each([
  [new GraphQLRequestError('changed', 200, [{ message: '', extensions: { code: 'STALE_WRITE' } }]), 'stale'],
  [new Error('lost response'), 'changed'],
  [new GraphQLRequestError('busy', 200, [{ message: '', extensions: { code: 'UNAVAILABLE', reason: 'BUSY' } }]), 'busy'],
] as const)('reads again without replay after %s', async (error, message) => {
  show({ state: 'ACTIVE' });
  const pause = await screen.findByRole('button', { name: t('PAUSE') });
  h.gql.mockRejectedValueOnce(error).mockResolvedValue(read({ state: 'PAUSED', expected: 'latest' }));
  fireEvent.click(pause);
  await screen.findByText(t(message));
  fireEvent.click(await screen.findByRole('button', { name: t('RESUME') }));
  expect(h.gql.mock.calls.slice(1).map(c => c[2])).toEqual([
    { expected, action: 'PAUSE' }, expect.anything(), { expected: 'latest', action: 'RESUME' },
  ]);
});

it('says why the export cannot go on, and that its newest run is not published', async () => {
  show({ state: 'RESTORE_HOLD', runs: { nodes: [{ cycle: '2026-12-01T00:00:00Z', state: 'FROZEN' }], nextCursor: 'older' } });
  await screen.findByText(/restored from a backup, or giving up/);
  screen.getByText('This run is not published yet.');
  expect(screen.queryByText(t('empty'))).toBeNull();
});

it('pages runs and requests gaps only on demand', async () => {
  const run = { cycle: '2026-12-01T00:00:00Z', state: 'PUBLISHED', readings: 71, published: 69, missing: 2, rootKey: 'root' };
  show({ runs: { nodes: [run], nextCursor: 'older' } });
  await screen.findByText('71');
  screen.getByText('69');
  screen.getByText('root');
  screen.getByText('2');
  expect(h.gql.mock.calls[0][2].withGaps).toBe(false);
  h.gql.mockResolvedValueOnce(read({ runs: { nodes: [{ ...run, gaps: { nodes: [
    { earliest: run.cycle, latest: run.cycle, expected: 43, missing: 2 },
  ], nextCursor: 'batch' } }], nextCursor: 'older' } }));
  fireEvent.click(button('gaps'));
  await screen.findByText(i18n.t('parquet:gap', { from: formatDateTime(run.cycle), to: formatDateTime(run.cycle), total: '43', missing: '2' }));
  expect(h.gql.mock.calls[1][2].withGaps).toBe(true);
  h.gql.mockResolvedValueOnce(read({ runs: { nodes: [run], nextCursor: 'older' } }));
  fireEvent.click(button('moreGaps'));
  await screen.findByText('71');
  expect(h.gql.mock.calls[2][2]).toMatchObject({ withGaps: true, gapAfter: 'batch' });
  fireEvent.click(button('next'));
  await waitFor(() => expect(h.gql.mock.calls[3][2]).toMatchObject({ after: 'older', withGaps: false }));
});
