// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { buildSchema, graphqlSync, GraphQLError } from 'graphql';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { decodeToken, GraphQLRequestError } from '@devicechain/client';
import BulkChangeDetailPage from './BulkChangeDetailPage';
import BulkChangesPage from './BulkChangesPage';
import { bulkAccess } from './access';

const { gql, auth } = vi.hoisted(() => ({
  gql: vi.fn(),
  auth: { claims: { typ: 'access', authorities: ['*'] }, stepUp: vi.fn() },
}));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => auth }));
vi.mock('@devicechain/client', async (original) => ({
  ...await original<typeof import('@devicechain/client')>(), gql,
}));

// Execute the actual documents and variables on the old schema. The new detail
// query must hit validation errors before the compatible read can succeed.
const schema = buildSchema(readFileSync(resolve(process.cwd(),
  '../../../backend/core/graphql/testdata/previous-release/device-management/schema.graphql'), 'utf8'));
const empty = { results: [], pagination: { pageStart: 0, pageEnd: 0, totalRecords: 0 } };
const sealed = {
  token: 'meters', name: 'Meter mode', kind: 'config.set', targetKind: 'DEVICE_LIST', dispatch: 'READY',
  evidence: 'OPEN', targetCount: 2, executor: 'IDLE', initiator: 'operator', reversalOf: null,
  contractVersion: 1, contractDigest: 'sealed-digest', contract: JSON.stringify({
    v: 1, kind: 'config.set', planDigest: 'sealed-plan',
    intent: { key: 'mode', valueType: 'LONG', value: '7', unset: false },
    safety: { maxPostsPerSecond: 10, failureThreshold: 2, ambiguityThreshold: null, settleDeadlineSeconds: 86400 },
  }),
  planDigest: 'sealed-plan', safety: { effectivePostsPerSecond: 10 },
  progress: { planned: 1, posted: 0, refused: 1, skipped: 0, cancelled: 0, confirmed: 0,
    serverApplied: 0, failed: 0, superseded: 0, ambiguous: 0, resolved: 0, awaitingEvidence: 0 },
};
const plan = { admittedCount: 1, refusedCount: 1, planDigest: 'preview-plan', contractDigest: 'unsealed',
  refusals: [{ ordinal: 2, token: 'retired', code: 'TARGET_NOT_FOUND' }] };
const resume = { withinContract: true, thresholdStillExceeded: false, contract: sealed.contract, contractDigest: 'resume-digest' };
const reversal = { reversibleCount: 8, changedSinceCount: 2, redactedCount: 1, alreadyReversedCount: 3,
  notPostedCount: 4, planDigest: 'reverse-plan' };
const server = {
  bulkChanges: () => empty, bulkChangeLines: () => empty,
  bulkChange: vi.fn(), planBulkChange: vi.fn(), createBulkChange: vi.fn(), startBulkChange: vi.fn(),
  pauseBulkChange: vi.fn(), abortBulkChange: vi.fn(), previewBulkChangeResume: vi.fn(), resumeBulkChange: vi.fn(),
  previewBulkChangeReversal: vi.fn(), reverseBulkChange: vi.fn(),
};

function refuse(code: string) {
  return () => { throw new GraphQLError('private diagnostics', { extensions: { code } }); };
}

beforeEach(() => {
  vi.resetAllMocks();
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  auth.claims.authorities = ['*'];
  server.bulkChange.mockReturnValue(sealed);
  server.planBulkChange.mockReturnValue(plan);
  server.createBulkChange.mockReturnValue(sealed);
  server.startBulkChange.mockReturnValue({ dispatch: 'RUNNING' });
  server.pauseBulkChange.mockReturnValue({ dispatch: 'PAUSED' });
  server.abortBulkChange.mockReturnValue({ dispatch: 'ABORTED' });
  server.previewBulkChangeResume.mockReturnValue(resume);
  server.resumeBulkChange.mockReturnValue({ dispatch: 'RUNNING' });
  server.previewBulkChangeReversal.mockReturnValue(reversal);
  server.reverseBulkChange.mockReturnValue({ ...sealed, token: 'reversed' });
  gql.mockImplementation(async (_area, document, variables) => {
    const { data, errors } = graphqlSync({ schema, source: String(document), rootValue: server, variableValues: variables });
    if (errors) throw new GraphQLRequestError(errors[0].message, 200,
      errors.map(({ message, extensions }) => ({ message, extensions })));
    return data;
  });
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

function visit(list = false) {
  return render(<MemoryRouter initialEntries={[list ? '/bulk-changes' : '/bulk-changes/meters']}>
    <Routes>
      <Route path="/bulk-changes" element={<BulkChangesPage />} />
      <Route path="/bulk-changes/:token" element={<BulkChangeDetailPage />} />
    </Routes>
  </MemoryRouter>);
}

async function click(name: string) {
  fireEvent.click(await screen.findByRole('button', { name }));
}

function fill(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

async function create() {
  visit(true);
  await click('Start a change');
  fill('Device tokens', 'meter-1\nretired');
  fill('Name', 'Meter mode');
  fill('Shared setting key', 'mode');
  fill('Value', 'eco');
  fill('Pause after failures', '2');
  await click('Preview plan');
  expect(await screen.findByText('Admitted 1 · Refused 1')).toBeTruthy();
  expect(screen.getByText('retired')).toBeTruthy();
  expect(screen.getByText(/Device not found/)).toBeTruthy();
  await click('Create change');
}

it('preserves empty strings, omits unset values and replans edits under a new token', async () => {
  auth.claims.authorities = ['device:read', 'device:write', 'fleet:operate'];
  visit(true);
  await click('Start a change');
  expect(screen.getByRole('heading', { name: 'Set configuration' })).toBeTruthy();
  expect(screen.queryByText('Preview')).toBeNull();
  fill('Device tokens', ' meter-1\nmeter-1\nretired');
  fill('Name', 'Meter mode');
  fill('Shared setting key', 'mode');
  await click('Preview plan');
  await click('Back');
  fireEvent.keyDown(screen.getByRole('combobox', { name: /Value type/ }), { key: 'Enter' });
  fireEvent.click(screen.getByRole('option', { name: 'Remove setting' }));
  await click('Preview plan');
  await click('Create change');
  await screen.findByText('Start change');
  const [first, second] = server.planBulkChange.mock.calls.map(([args]) => args.request);
  // Pin the variables before GraphQL coercion, including the absence of otaAssign.
  // The previous-release exemptions cover only that unused input field.
  const requests = gql.mock.calls.flatMap(([, , variables]) => variables?.request ? [variables.request] : []);
  expect(requests).toHaveLength(3);
  for (const request of requests) {
    expect(Object.keys(request).sort()).toEqual(['configSet', 'deviceTokens', 'kind', 'name', 'safety', 'token']);
    expect(request.kind).toBe('config.set');
  }
  expect(requests[2]).toStrictEqual(requests[1]);
  expect(first.deviceTokens).toEqual(['meter-1', 'retired']);
  expect(first.configSet).toEqual({ key: 'mode', valueType: 'STRING', value: '' });
  expect(second.configSet).toEqual({ key: 'mode', unset: true });
  expect(second.token).not.toBe(first.token);
  expect(server.createBulkChange.mock.calls[0][0].request).toEqual(second);
});

it('keeps start unavailable when the contract no longer matches the header', async () => {
  server.bulkChange.mockReturnValueOnce(sealed).mockReturnValue({ ...sealed, contractDigest: 'new-digest' });
  visit();
  await screen.findByText('The contract is unavailable.');
  expect(screen.queryByText('Start change')).toBeNull();
  expect(screen.queryByRole('checkbox')).toBeNull();
});

it.each([{ targetKind: 'SNAPSHOT' }, { kind: 'facets.set' }])('leaves Preview operations read-only (%j)', async other => {
  server.bulkChange.mockReturnValue({ ...sealed, ...other });
  visit();
  await screen.findByText('View contract JSON');
  expect(screen.queryByText('Start change')).toBeNull();
  expect(screen.queryByText('Abort')).toBeNull();
});

it('retries the frozen request and never starts automatically after create', async () => {
  server.createBulkChange.mockImplementationOnce(refuse('UNAVAILABLE'));
  await create();
  await screen.findByRole('alert');
  await click('Create change');
  expect(await screen.findByText('sealed-digest')).toBeTruthy();
  expect(await screen.findByText(/plan changed since preview/)).toBeTruthy();
  const args = server.planBulkChange.mock.calls[0][0];
  expect(args.request).toEqual({
    name: 'Meter mode', token: expect.any(String), deviceTokens: ['meter-1', 'retired'], kind: 'config.set',
    configSet: { key: 'mode', valueType: 'STRING', value: 'eco' },
    safety: { maxPostsPerSecond: 10, failureThreshold: 2, settleDeadlineSeconds: 86400 },
  });
  expect(server.createBulkChange.mock.calls.map(([input]) => input)).toEqual([args, args]);
  expect((screen.getByRole('button', { name: 'Start change' }) as HTMLButtonElement).disabled).toBe(true);
  expect(server.startBulkChange).not.toHaveBeenCalled();
});

it('starts only with the displayed sealed digest after fresh review', async () => {
  await create();
  const confirm = await screen.findByRole('checkbox', { name: /I reviewed this contract/ });
  const summary = within(screen.getByLabelText('Summary of this change'));
  expect(summary.getByText('Devices').parentElement?.textContent).toBe('Devices2');
  expect(summary.getByText('mode')).toBeTruthy();
  expect(summary.getByText('7')).toBeTruthy();
  expect(summary.getByText(/Whole number/)).toBeTruthy();
  expect(summary.getByText('86,400')).toBeTruthy();
  expect(summary.getByText('(1 day)')).toBeTruthy();
  expect(screen.queryByText(/"intent"/)).toBeNull();
  const toggle = screen.getByRole('button', { name: 'View contract JSON' });
  expect(toggle.getAttribute('aria-expanded')).toBe('false');
  fireEvent.click(toggle);
  expect(screen.getByText(/"intent"/)).toBeTruthy();
  fireEvent.click(confirm);
  await click('Start change');
  expect(server.startBulkChange.mock.calls[0][0]).toEqual({ token: 'meters', contractDigest: 'sealed-digest' });
  expect(gql.mock.calls.some(([, doc]) => String(doc).includes('BulkChangeWithoutRetryDiagnostics'))).toBe(true);
});

it.each([['device:read'], ['device:read', 'fleet:operate'], ['device:read', 'device:write']])(
  'requires both grants to operate (%s, %s)', async (...authorities) => {
    auth.claims.authorities = authorities;
    visit(true);
    await screen.findByText('There are no bulk changes yet.');
    expect(screen.queryByText('Start a change')).toBeNull();
    cleanup();
    visit();
    await screen.findByText('View contract JSON');
    expect(screen.queryByText('Start change')).toBeNull();
    expect(!!screen.queryByText('Abort')).toBe(authorities.includes('device:write'));
  });

it('excludes scoped, delegated and service sessions even with wildcard access', () => {
  for (const extra of [{ scp: ['group:east'] }, { typ: 'service' }, { client_id: 'agent' },
    { aud: ['api'] }, { scope: 'read' }, { authorities: ['*', 'alarm:propose'] }]) {
    const claims = decodeToken('x.' + btoa(JSON.stringify({ typ: 'access', authorities: ['*'], ...extra })) + '.x');
    expect(claims).toBeTruthy();
    expect(bulkAccess(claims)).toEqual({ read: false, stop: false, operate: false });
  }
});

it('keeps pause and abort after losing fleet:operate', async () => {
  auth.claims.authorities = ['device:read', 'device:write', 'fleet:operate'];
  server.bulkChange.mockReturnValue({ ...sealed, dispatch: 'RUNNING' });
  visit();
  await screen.findByText('Pause');
  auth.claims.authorities = ['device:read', 'device:write'];
  await click('Refresh');
  server.pauseBulkChange.mockImplementation(() => {
    server.bulkChange.mockReturnValue({ ...sealed, dispatch: 'PAUSED' });
    return { dispatch: 'PAUSED' };
  });
  await click('Pause');
  await screen.findByText('Dispatch · Paused');
  expect(server.pauseBulkChange.mock.calls[0][0]).toEqual({ token: 'meters' });
  expect(screen.queryByText('Preview resume')).toBeNull();
  await click('Abort');
  expect(server.abortBulkChange).not.toHaveBeenCalled();
  await click('Abort permanently');
  expect(server.abortBulkChange.mock.calls[0][0]).toEqual({ token: 'meters' });
});

it.each(['DRAFT', 'PLANNING', 'DISPATCHED', 'ABORTED'])('limits controls in %s', async dispatch => {
  server.bulkChange.mockReturnValue({ ...sealed, dispatch, reversalOf: { token: 'original' } });
  visit();
  await screen.findByText('View contract JSON');
  for (const label of ['Start change', 'Pause', 'Abort', 'Preview resume', 'Reverse change']) {
    expect(screen.queryByText(label)).toBeNull();
  }
});

it('binds resume to the preview digest and exact limits, blocking unsafe previews', async () => {
  server.bulkChange.mockReturnValue({ ...sealed, dispatch: 'PAUSED' });
  server.previewBulkChangeResume.mockReturnValueOnce({ ...resume, withinContract: false })
    .mockReturnValueOnce({ ...resume, thresholdStillExceeded: true });
  visit();
  await screen.findByText('Preview resume');
  fill('Changes per second (1–50)', '4');
  for (const alert of [/exceed the approved/, /threshold is still/]) {
    await click('Preview resume');
    await screen.findByText(alert);
    await click('Resume');
    expect(server.resumeBulkChange).not.toHaveBeenCalled();
    await click('Back');
  }
  await click('Preview resume');
  expect(await screen.findByText('resume-digest')).toBeTruthy();
  await click('Resume');
  expect(server.resumeBulkChange.mock.calls[0][0]).toEqual({
    token: 'meters', safety: { maxPostsPerSecond: 4 }, contractDigest: 'resume-digest',
  });
});

async function override() {
  server.bulkChange.mockReturnValue({ ...sealed, dispatch: 'DISPATCHED' });
  server.reverseBulkChange.mockImplementationOnce(refuse('STEP_UP_REQUIRED'));
  visit();
  await click('Reverse change');
  fireEvent.click(screen.getByRole('checkbox'));
  await click('Preview reversal');
  expect(await screen.findByText('Changed since')).toBeTruthy();
  expect(server.reverseBulkChange).not.toHaveBeenCalled();
  await click('Create reversal');
  await screen.findByRole('dialog');
}

it('does not replay after cancel', async () => {
  await override();
  await click('Cancel');
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(auth.stepUp).not.toHaveBeenCalled();
  expect(server.reverseBulkChange).toHaveBeenCalledTimes(1);
});

it('replays the same reversal once after verification, then waits for explicit start', async () => {
  await override();
  server.bulkChange.mockReturnValue({ ...sealed, token: 'reversed', reversalOf: { token: 'meters' } });
  fill('Authenticator code', '123456');
  await click('Verify code');
  await screen.findByText('Start change');
  const args = server.previewBulkChangeReversal.mock.calls[0][0];
  expect(args.request.overrideChanged).toBe(true);
  expect(server.reverseBulkChange.mock.calls.map(([input]) => input)).toEqual([args, args]);
  expect(server.startBulkChange).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('checkbox'));
  await click('Start change');
  expect(server.startBulkChange.mock.calls[0][0]).toEqual({ token: 'reversed', contractDigest: sealed.contractDigest });
});

it('does not loop on a second verification refusal', async () => {
  await override();
  server.reverseBulkChange.mockImplementationOnce(refuse('STEP_UP_REQUIRED'));
  fill('Authenticator code', '123456');
  await click('Verify code');
  await screen.findByText(/Verification is unavailable/);
  expect(server.reverseBulkChange).toHaveBeenCalledTimes(2);
  expect(screen.queryByRole('dialog')).toBeNull();
});

it.each(['BULK_CHANGES_NOT_ACTIVATED', 'ACTIVATION_CHECK_UNAVAILABLE', 'OPERATION_NEWER_THAN_SERVER'])(
  'explains retry for %s', async code => {
    server.startBulkChange.mockImplementationOnce(refuse(code));
    visit();
    fireEvent.click(await screen.findByRole('checkbox'));
    await click('Start change');
    await screen.findByText(/Retry after activation/);
    expect(screen.queryByText('private diagnostics')).toBeNull();
  });

it('explains enrollment without opening verification', async () => {
  server.bulkChange.mockReturnValue({ ...sealed, dispatch: 'ABORTED' });
  server.reverseBulkChange.mockImplementationOnce(refuse('SECOND_FACTOR_REQUIRED'));
  visit();
  await click('Reverse change');
  fireEvent.click(screen.getByRole('checkbox'));
  await click('Preview reversal');
  await click('Create reversal');
  await screen.findByText(/Set up an authenticator app/);
  expect(screen.queryByRole('dialog')).toBeNull();
});

it('names value types in plain words and spells the deadline in plain units as it is typed', async () => {
  visit(true);
  await click('Start a change');
  expect(screen.getAllByText('Text').length).toBeGreaterThan(0);
  expect(screen.getByText('That is 1 day.')).toBeTruthy();
  fill('Response deadline (seconds)', '5400');
  expect(screen.getByText('That is 1 hour 30 minutes.')).toBeTruthy();
  fireEvent.keyDown(screen.getByRole('combobox', { name: /Value type/ }), { key: 'Enter' });
  expect(screen.getAllByRole('option').map(option => option.textContent))
    .toEqual(['Text', 'Whole number', 'Decimal number', 'True/false', 'JSON', 'Remove setting']);
  expect(screen.getByLabelText('Pause after unclear results')).toBeTruthy();
  expect(screen.queryByText(/STRING|LONG|ambiguous|Posts per second/)).toBeNull();
});

it('says a removal in words and tolerates a contract of another shape', async () => {
  server.bulkChange.mockReturnValue({ ...sealed, contract: JSON.stringify({
    kind: 'config.set', intent: { key: 'mode', unset: true }, safety: { settleDeadlineSeconds: 90061 } }) });
  visit();
  const summary = within(await screen.findByLabelText('Summary of this change'));
  expect(summary.getByText('Remove the setting')).toBeTruthy();
  expect(summary.getByText('(1 day 1 hour 1 minute)')).toBeTruthy();
  cleanup();
  server.bulkChange.mockReturnValue({ ...sealed, contract: '{"waveSizes":[1]}' });
  visit();
  await screen.findByText('View contract JSON');
  expect(screen.queryByLabelText('Summary of this change')).toBeNull();
});
