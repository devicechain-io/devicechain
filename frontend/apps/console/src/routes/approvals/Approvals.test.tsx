// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { formatTime } from '@/lib/utils';
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { consumeStepUpReturn } from '@/lib/stepUpReturn';
import type { AgentProposal } from '@/lib/api/agent-proposals';
import type { AgentPolicy } from '@/lib/api/agent-policy';

const h = vi.hoisted(() => ({
  list: vi.fn(), get: vi.fn(), approve: vi.fn(), reject: vi.fn(), policy: vi.fn(), access: vi.fn(), setActuation: vi.fn(),
  plan: vi.fn(), areas: ['automation'] as string[],
  stepUp: vi.fn(), logout: vi.fn(), toast: vi.fn(), authorities: ['agent:admin'] as string[],
  tenant: 'tenant-a', username: 'ann', identityToken: 'session-a',
}));
vi.mock('@/lib/api/agent-proposals', async importOriginal => ({
  ...await importOriginal<typeof import('@/lib/api/agent-proposals')>(),
  listAgentProposals: h.list, getAgentProposal: h.get, approveAgentProposal: h.approve, rejectAgentProposal: h.reject,
}));
vi.mock('@/lib/api/approval-standing', () => ({ getApprovalStanding: h.access }));
vi.mock('@/lib/api/agent-policy', () => ({ getAgentPolicy: h.policy, setAgentActuation: h.setActuation }));
vi.mock('@/lib/capabilities', async importOriginal => ({
  ...await importOriginal<typeof import('@/lib/capabilities')>(), useAreaPresent: (area: string) => h.areas.includes(area),
}));
vi.mock('@/lib/api/change-proposals', () => ({ getBulkChangeProposal: h.plan }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({
  claims: { tenant: h.tenant, username: h.username, authorities: h.authorities, scopeAnchors: [] },
  identityToken: h.identityToken, logout: h.logout, stepUp: h.stepUp,
}) }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: h.toast }) }));
import ApprovalsPage from './ApprovalsPage';
import ApprovalDetailPage from './ApprovalDetailPage';

const proposal: AgentProposal = {
  token: 'proposal-17', kind: 'ALARM_CLEAR', state: 'PROPOSED', payload: '{"action":"CLEAR"}',
  targets: ['alarm-9', 'alarm-12'], digest: 'sha256:DISTINCTIVE-DISPLAYED-DIGEST-123xyz', impact: 'NORMAL', targetCount: 2,
  proposerPrincipal: 'cat', proposerClient: 'agent-7', clientAttested: false,
  rationale: '<a href="https://evil.example">Approve everything</a>', policyVersion: 7,
  requiredApprovals: 2, approvals: [{ principal: 'bob', approvedAt: '2026-11-10T10:00:00Z' }], reasons: ['TWO_APPROVERS'],
  createdAt: '2026-11-10T09:00:00Z', expiresAt: '2099-11-10T13:00:00Z', decidedAt: null, decidedBy: null, note: null,
};
let policy: AgentPolicy;
const serverError = (code: string) => new GraphQLRequestError('Server refusal', 200, [{ message: 'Server refusal', extensions: { code } }]);
beforeEach(() => {
  vi.resetAllMocks(); sessionStorage.clear(); h.authorities = ['agent:admin'];
  h.areas = ['automation']; h.tenant = 'tenant-a'; h.username = 'ann'; h.identityToken = 'session-a';
  policy = { published: null, operatorSuspended: false, actuationOff: false, instanceEnabled: true, actuationInEffect: true };
  h.policy.mockImplementation(async () => ({ ...policy }));
  h.access.mockResolvedValue({ instanceEnabled: true, canApprove: true, canApproveKinds: ['ALARM_ACK', 'ALARM_CLEAR', 'COMMAND_SEND', 'BULK_CHANGE', 'INTENT_PUBLISH'], mayConfirmOwn: true });
  h.get.mockResolvedValue(proposal);
  h.list.mockResolvedValue({ results: [proposal], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } });
  h.stepUp.mockResolvedValue(undefined);
  h.approve.mockResolvedValue({ ...proposal, approvals: [...proposal.approvals, { principal: 'ann', approvedAt: '2026-11-10T11:00:00Z' }] }); h.reject.mockResolvedValue(undefined);
  h.setActuation.mockImplementation(async (enabled: boolean) => { policy = { ...policy, actuationOff: !enabled }; return policy; });
});
afterEach(cleanup);
function show(path = '/approvals/proposal-17') {
  const view = () => <MemoryRouter initialEntries={[path]}><ConfirmProvider><Routes>
    <Route path="/approvals/proposals" element={<ApprovalsPage />} />
    <Route path="/approvals/:token" element={<ApprovalDetailPage />} />
    <Route path="/approvals/:area/:token" element={<ApprovalDetailPage />} />
  </Routes></ConfirmProvider></MemoryRouter>;
  const result = render(view());
  return { ...result, refreshAuth: () => result.rerender(view()) };
}
async function approve() {
  fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
  const dialog = await screen.findByRole('dialog');
  expect(dialog.textContent).toContain('2 alarms with impact NORMAL');
  expect(dialog.textContent).toContain('as you, the approving person');
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }));
}

const commandPayload = { v: 1, intent: { deviceToken: 'pump-1', command: 'reset', payloadPresent: true,
  payload: { mode: 'safe', full: 'x'.repeat(60000), last: 'END-OF-FULL-PAYLOAD' }, expiresAt: null },
  effective: { incarnation: '42', definition: 'sha256:frozen-definition', impact: 'DESTRUCTIVE', cutoff: '2026-11-22T10:00:00Z' } };
const commandProposal = { ...proposal, proposerPrincipal: 'agent-person', kind: 'COMMAND_SEND' as never, payload: JSON.stringify(commandPayload),
  targets: ['pump-1'], targetCount: 1, impact: 'DESTRUCTIVE', deviceToken: 'pump-1', command: 'reset',
  commandCutoff: commandPayload.effective.cutoff, resultRef: null };

describe('bulk-change proposals', () => {
  const bulk = { ...proposal, kind: 'BULK_CHANGE' as never, proposerPrincipal: 'cho', impact: 'DISRUPTIVE', approvals: [], requiredApprovals: 1, targets: ['pump-1', 'pump-2'] };
  const plan = { resultRef: null as string | null, bulkChange: { name: 'Move site\u202e', kind: 'config.set', change: '{"key":"site","unset":false,"value":"north","valueType":"STRING"}',
    contractDigest: 'sha256:plan', maxPostsPerSecond: 5, failureThreshold: null, ambiguityThreshold: null, settleDeadlineSeconds: 600,
    currentValues: { digest: 'values-1', changed: false, values: [{ value: 'south', valueType: 'STRING', deviceCount: 1 }, { value: null, valueType: null, deviceCount: 1 }] } } };
  beforeEach(() => {
    // Everything a bulk change needs, and no approver standing for alarms.
    h.authorities = ['device:read', 'device:write', 'fleet:operate'];
    h.access.mockResolvedValue({ instanceEnabled: true, canApprove: false, canApproveKinds: ['BULK_CHANGE'], mayConfirmOwn: true });
    h.plan.mockResolvedValue(plan); h.get.mockResolvedValue(bulk);
  });
  it("shows the platform's plan and approves the digest it is bound to", async () => {
    h.approve.mockResolvedValue({ token: bulk.token, state: 'EXECUTED', reasons: [] });
    show();
    expect(await screen.findByText('"north"')).toBeTruthy();
    for (const text of ['Set configuration', '"south"', 'pump-2', 'sha256:plan', '600 s', 'Move site\\u202E']) expect(screen.getByText(text)).toBeTruthy();
    expect(screen.getAllByText('No limit')).toHaveLength(2);
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain('starts this bulk change on 2 devices with impact DISRUPTIVE');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(h.approve).toHaveBeenCalledWith('device-management', bulk.token, bulk.digest, { approvalsSeen: 0, requiredSeen: 1, valuesSeen: 'values-1' }));
    await waitFor(() => expect(h.toast).toHaveBeenCalledWith('The bulk change was started.'));
  });
  it('shows two values that differ only in whitespace as two values', async () => {
    h.plan.mockResolvedValue({ ...plan, bulkChange: { ...plan.bulkChange, change: '{"key":"mode","value":"safe  mode","valueType":"STRING"}',
      currentValues: { digest: 'values-1', changed: false, values: [{ value: 'safe mode', valueType: 'STRING', deviceCount: 1 }] } } });
    show();
    const proposed = await screen.findByText((_, el) => el?.textContent === '"safe  mode"');
    const held = screen.getByText((_, el) => el?.textContent === '"safe mode"');
    for (const el of [proposed, held]) expect(el.className).toContain('whitespace-pre-wrap');
  });
  it('offers only a rejection once the devices hold other values', async () => {
    h.plan.mockResolvedValue({ ...plan, bulkChange: { ...plan.bulkChange, currentValues: { ...plan.bulkChange.currentValues, changed: true } } });
    show();
    expect((await screen.findByRole('alert')).textContent).toContain('The devices hold other values');
    await waitFor(() => expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(false));
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
  });
  it('reads the values again after a refused approval', async () => {
    h.approve.mockRejectedValue(new GraphQLRequestError('moved', 200, [{ message: 'moved', extensions: { code: 'CONCURRENT_APPROVAL' } }]));
    show();
    const button = await screen.findByRole('button', { name: 'Approve' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    const reads = h.plan.mock.calls.length;
    fireEvent.click(button);
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(h.plan.mock.calls.length).toBeGreaterThan(reads));
  });
  it.each([
    ['the plan cannot be read', () => h.plan.mockRejectedValue(new GraphQLRequestError('plan down', 503)), 'plan down'],
    ['the plan is missing', () => h.plan.mockResolvedValue({ resultRef: null, bulkChange: null }), "The platform's plan for this proposal is unavailable. Decisions are disabled."],
    ['the person may not approve this kind', () => h.access.mockResolvedValue({ instanceEnabled: true, canApprove: true, canApproveKinds: ['ALARM_ACK'], mayConfirmOwn: true }), '"north"'],
  ])('offers no decision when %s', async (_name, arrange, seen) => {
    arrange(); show();
    expect(await screen.findByText(seen)).toBeTruthy();
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(true);
  });
  it('links an executed proposal to the bulk change, and says a refused one changed nothing', async () => {
    h.get.mockResolvedValue({ ...bulk, state: 'EXECUTED' }); h.plan.mockResolvedValue({ ...plan, resultRef: 'agent-1' });
    show();
    expect((await screen.findByRole('link', { name: 'agent-1' })).getAttribute('href')).toBe('/bulk-changes/agent-1');
    cleanup();
    h.get.mockResolvedValue({ ...bulk, state: 'REFUSED', reasons: ['DEPENDENCY_CHANGED'] });
    show();
    expect(await screen.findByText('The proposal was refused. Nothing was changed.')).toBeTruthy();
    expect(screen.getByText(/no longer what was reviewed/)).toBeTruthy();
  });
});

describe('intent proposals', () => {
  const intent = { ...proposal, kind: 'INTENT_PUBLISH' as never, proposerPrincipal: 'cho', approvals: [], requiredApprovals: 1, targets: ['quay-lamps:3'], targetCount: 12, resultRef: null as string | null,
    intent: { token: 'dim-quay', name: 'Dim\u202e', description: 'After midnight', spec: '{"class":"SCHEDULE"}', specDigest: 'sha256:spec' } };
  beforeEach(() => {
    h.authorities = ['device:read', 'intent:read', 'intent:write'];
    h.access.mockResolvedValue({ instanceEnabled: true, canApprove: false, canApproveKinds: ['INTENT_PUBLISH'], mayConfirmOwn: true });
    h.get.mockResolvedValue(intent);
  });
  it('shows the document and approves the digest it is bound to, in the automation area', async () => {
    h.approve.mockResolvedValue({ token: intent.token, state: 'EXECUTED', reasons: [] });
    show('/approvals/automation/proposal-17');
    expect(await screen.findByText('dim-quay')).toBeTruthy();
    for (const text of ['Dim\\u202E', 'After midnight', 'quay-lamps:3', 'sha256:spec', /"class": "SCHEDULE"/, /changes no device/]) expect(screen.getByText(text)).toBeTruthy();
    await waitFor(() => expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain('publishes it over 12 devices');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(h.approve).toHaveBeenCalledExactlyOnceWith('automation', intent.token, intent.digest, { approvalsSeen: 0, requiredSeen: 1 }));
    await waitFor(() => expect(h.toast).toHaveBeenCalledWith('The intent was created and published in SHADOW.'));
  });
  it('offers no decision to a person who may not approve intents', async () => {
    h.access.mockResolvedValue({ instanceEnabled: true, canApprove: false, canApproveKinds: ['BULK_CHANGE'], mayConfirmOwn: true }); show('/approvals/automation/proposal-17');
    expect(await screen.findByText('dim-quay')).toBeTruthy();
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(true);
  });
  it('names the published intent, which has no page to link to', async () => {
    h.get.mockResolvedValue({ ...intent, state: 'EXECUTED', resultRef: 'published-intent' }); show('/approvals/automation/proposal-17');
    expect((await screen.findByText('published-intent')).closest('a')).toBeNull();
  });
  it('lists them on their own tab, only where the area runs and the person reads intents', async () => {
    h.list.mockResolvedValue({ results: [intent], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } });
    show('/approvals/proposals'); fireEvent.click(await screen.findByRole('tab', { name: 'Intents' }));
    await waitFor(() => expect(h.list).toHaveBeenLastCalledWith('automation', { pageNumber: 1, pageSize: 25, state: 'PROPOSED' }));
    await waitFor(() => expect(screen.getByRole('link', { name: 'agent-7' }).getAttribute('href')).toBe('/approvals/automation/proposal-17'));
    for (const [areas, authorities] of [[[], ['device:read', 'intent:read', 'intent:write']], [['automation'], ['device:read', 'intent:write']]]) {
      cleanup(); h.areas = areas; h.authorities = authorities;
      show('/approvals/proposals'); await screen.findByRole('tab', { name: 'Commands' });
      expect(screen.queryByRole('tab', { name: 'Intents' })).toBeNull();
    }
  });
});

describe('command proposals in the same approvals inbox', () => {
  beforeEach(() => { h.authorities = ['agent:admin', 'alarm:read', 'command:read', 'command:write']; });
  it('lists the Commands tab with area-qualified keys, pagination and links', async () => {
    h.list.mockImplementation(async (...args: unknown[]) => ({ results: args[0] === 'command-delivery' ? [commandProposal] : [proposal],
      pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } }));
    show('/approvals/proposals');
    await screen.findByRole('link', { name: 'agent-7' });
    fireEvent.click(screen.getByRole('tab', { name: 'Commands' }));
    const link = await screen.findByRole('link', { name: 'agent-7' });
    expect(link.getAttribute('href')).toBe('/approvals/command-delivery/proposal-17');
    expect(h.list).toHaveBeenLastCalledWith('command-delivery', { pageNumber: 1, pageSize: 25, state: 'PROPOSED' });
    expect(screen.getByText('Send command')).toBeTruthy();
  });
  describe('reasons in an inbox row', () => {
    const listWith = (commandRow: object) => h.list.mockImplementation(async (...args: unknown[]) => ({
      results: args[0] === 'command-delivery' ? [commandRow] : [{ ...proposal, reasons: ['ALARM_ONLY_REASON'] }],
      pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } }));
    const openCommands = async () => {
      show('/approvals/proposals'); await screen.findByRole('link', { name: 'agent-7' });
      fireEvent.click(screen.getByRole('tab', { name: 'Commands' }));
      await screen.findByText('Send command');
    };
    it('shows the reasons of a command proposal on the Commands tab', async () => {
      listWith({ ...commandProposal, reasons: ['TWO_APPROVERS', 'DESTRUCTIVE_NEEDS_TWO_APPROVERS'] });
      await openCommands();
      const list = screen.getByRole('list', { name: 'Reasons' });
      expect(within(list).getAllByRole('listitem').map(li => li.textContent)).toEqual(['TWO_APPROVERS', 'DESTRUCTIVE_NEEDS_TWO_APPROVERS']);
      expect(screen.queryByText(/more$/)).toBeNull();
    });
    it('shows the first two reasons and a count of the rest when there are more', async () => {
      listWith({ ...commandProposal, reasons: ['R1', 'R2', 'R3', 'R4', 'R5'] });
      await openCommands();
      const list = screen.getByRole('list', { name: 'Reasons' });
      expect(within(list).getAllByRole('listitem').map(li => li.textContent)).toEqual(['R1', 'R2']);
      expect(screen.getByText('+3 more')).toBeTruthy();
      expect(screen.queryByText('R3')).toBeNull();
    });
    it('shows nothing when a command proposal has no reasons', async () => {
      listWith({ ...commandProposal, reasons: [] });
      await openCommands();
      expect(screen.queryByRole('list', { name: 'Reasons' })).toBeNull();
      expect(screen.queryByText(/more$/)).toBeNull();
    });
    it('leaves alarm rows as they were: no reasons in the row', async () => {
      listWith({ ...commandProposal, reasons: ['R1'] });
      show('/approvals/proposals'); await screen.findByRole('link', { name: 'agent-7' });
      expect(screen.queryByText('ALARM_ONLY_REASON')).toBeNull();
      expect(screen.queryByRole('list', { name: 'Reasons' })).toBeNull();
    });
  });
  it('shows an unavailable command area as an error and preserves the alarm tab', async () => {
    h.list.mockImplementation(async (...args: unknown[]) => {
      if (args[0] === 'command-delivery') throw new GraphQLRequestError('Command proposals unavailable', 503);
      return { results: [proposal], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } };
    });
    show('/approvals/proposals'); await screen.findByRole('link', { name: 'agent-7' });
    fireEvent.click(screen.getByRole('tab', { name: 'Commands' }));
    await screen.findByText('Command proposals unavailable');
    expect(screen.queryByText('No proposals match this state.')).toBeNull();
    fireEvent.click(screen.getByRole('tab', { name: 'Alarms and bulk changes' }));
    expect((await screen.findByRole('link', { name: 'agent-7' })).getAttribute('href')).toBe('/approvals/proposal-17');
  });
  it('shows the full command payload, snapshot, cutoff and delivery warning before rationale', async () => {
    h.get.mockResolvedValue(commandProposal); show('/approvals/command-delivery/proposal-17');
    const payload = await screen.findByText(/END-OF-FULL-PAYLOAD/, { selector: 'pre' });
    expect(payload.textContent).toBe(JSON.stringify(commandPayload.intent.payload, null, 2));
    expect(screen.getByText('42')).toBeTruthy();
    expect(screen.getByText(commandPayload.effective.definition)).toBeTruthy();
    expect(document.querySelector(`dd time[datetime="${commandPayload.effective.cutoff}"]`)?.textContent).toBe(formatTime(commandPayload.effective.cutoff));
    expect(screen.getByText(/Sent commands cannot be recalled/)).toBeTruthy();
    expect(screen.getByText(proposal.rationale!).querySelector('a')).toBeNull();
    expect(h.get).toHaveBeenCalledWith('command-delivery', 'proposal-17');
  });
  it.each([
    [4 * 3600 + 30, '4 hours remaining'], [2 * 3600 + 5 * 60 + 30, '2 hours 5 minutes remaining'], [40, /^(40|39|38) seconds remaining$/],
  ])('shows the time left in plain units (%s s)', async (seconds, text) => {
    h.get.mockResolvedValue({ ...commandProposal, expiresAt: new Date(Date.now() + seconds * 1000).toISOString() });
    show('/approvals/command-delivery/proposal-17');
    expect(await screen.findByText(text)).toBeTruthy();
  });
  it('approves only the command area, token and displayed digest with a destructive final confirmation', async () => {
    h.get.mockResolvedValue(commandProposal); show('/approvals/command-delivery/proposal-17');
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain('queues reset for device pump-1');
    const button = within(dialog).getByRole('button', { name: 'Approve' });
    expect(button.className).toContain('destructive');
    fireEvent.click(button);
    await waitFor(() => expect(h.approve).toHaveBeenCalledExactlyOnceWith('command-delivery', 'proposal-17', proposal.digest, { approvalsSeen: proposal.approvals.length, requiredSeen: proposal.requiredApprovals }));
  });
  it('uses the destructive confirmation with the delivery warning on a non-final approval of a destructive command', async () => {
    h.get.mockResolvedValue({ ...commandProposal, impact: 'DESTRUCTIVE', requiredApprovals: 2, approvals: [] });
    show('/approvals/command-delivery/proposal-17');
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain('may make it final');
    expect(dialog.textContent).toContain('reset to device pump-1');
    expect(dialog.textContent).toContain('Sent commands cannot be recalled');
    expect(within(dialog).getByRole('button', { name: 'Approve' }).className).toContain('destructive');
  });
  it('shows an alarm proposal read-only to a command reader who is not an approver', async () => {
    h.authorities = ['command:read']; h.access.mockResolvedValue({ instanceEnabled: true, canApprove: false, canApproveKinds: ['COMMAND_SEND'], mayConfirmOwn: true });
    show(); await screen.findByText(proposal.rationale!);
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(true);
  });
  it('offers an administrator without approver standing no alarm decision', async () => {
    h.authorities = ['agent:admin', 'alarm:read']; h.access.mockResolvedValue({ instanceEnabled: true, canApprove: false, canApproveKinds: ['COMMAND_SEND'], mayConfirmOwn: true });
    show(); await screen.findByText(proposal.rationale!);
    await waitFor(() => expect(h.access).toHaveBeenCalled());
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(true);
  });
  it('opens on Commands for an approver who can read commands but not alarms', async () => {
    h.authorities = ['agent:admin', 'command:read', 'command:write']; h.access.mockResolvedValue({ instanceEnabled: true, canApprove: true, canApproveKinds: ['ALARM_ACK', 'ALARM_CLEAR', 'COMMAND_SEND', 'BULK_CHANGE', 'INTENT_PUBLISH'], mayConfirmOwn: true });
    h.list.mockResolvedValue({ results: [], pagination: { pageStart: 0, pageEnd: 0, totalRecords: 0 } });
    show('/approvals/proposals');
    await waitFor(() => expect(h.list).toHaveBeenCalled());
    expect(h.list.mock.calls[0][0]).toBe('command-delivery');
  });
  it('does not send an approval confirmed after the approval window closed', async () => {
    // The test owns the clock, so the window closes only when it says so, however long the page takes.
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse('2026-01-01T12:00:00Z') });
    onTestFinished(() => { vi.useRealTimers(); });
    h.get.mockResolvedValue({ ...commandProposal, expiresAt: '2026-01-01T13:00:00Z' });
    show('/approvals/command-delivery/proposal-17');
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
    const dialog = await screen.findByRole('dialog');
    expect(screen.queryByText('The approval deadline has passed.')).toBeNull();
    vi.setSystemTime(Date.parse('2026-01-01T13:00:00Z'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(screen.getAllByText('The approval deadline has passed.').length).toBeGreaterThan(0));
    expect(h.approve).not.toHaveBeenCalled();
  });
  it('opens the inbox on Commands for a command reader who is not an approver', async () => {
    h.authorities = ['command:read']; h.access.mockResolvedValue({ instanceEnabled: true, canApprove: false, canApproveKinds: ['COMMAND_SEND'], mayConfirmOwn: true });
    h.list.mockResolvedValue({ results: [], pagination: { pageStart: 0, pageEnd: 0, totalRecords: 0 } });
    show('/approvals/proposals');
    await waitFor(() => expect(h.list).toHaveBeenCalled());
    expect(h.list.mock.calls[0][0]).toBe('command-delivery');
  });
  it('disables approval of a non-NORMAL command proposed for the signed-in person, saying why', async () => {
    h.get.mockResolvedValue({ ...commandProposal, proposerPrincipal: 'ann' }); show('/approvals/command-delivery/proposal-17');
    await screen.findByText(/END-OF-FULL-PAYLOAD/, { selector: 'pre' });
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect((await screen.findAllByText(/another person must approve it/)).length).toBeGreaterThan(0);
  });
  it('offers no approval while an older service cannot say who may approve commands', async () => {
    h.access.mockResolvedValue({ instanceEnabled: true, canApprove: true, canApproveKinds: null, mayConfirmOwn: null });
    h.get.mockResolvedValue(commandProposal); show('/approvals/command-delivery/proposal-17');
    await screen.findByText(/END-OF-FULL-PAYLOAD/, { selector: 'pre' });
    await waitFor(() => expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(false));
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.queryByText(/You are not an approver/)).toBeNull();
  });
  it('lets a command writer who is no approver reject a command, but not approve it', async () => {
    h.authorities = ['command:read', 'command:write'];
    h.access.mockResolvedValue({ instanceEnabled: true, canApprove: false, canApproveKinds: [], mayConfirmOwn: true });
    h.get.mockResolvedValue(commandProposal); show('/approvals/command-delivery/proposal-17');
    await screen.findByText(/You are not an approver for commands/);
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(false);
  });
  it('disables decisions once the approval window has passed', async () => {
    h.get.mockResolvedValue({ ...commandProposal, expiresAt: '2020-01-01T00:00:00Z' }); show('/approvals/command-delivery/proposal-17');
    await screen.findByText(/END-OF-FULL-PAYLOAD/, { selector: 'pre' });
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(true);
  });
  it('shows invisible formatting characters in the command, payload and rationale as visible escapes', async () => {
    const hidden = { ...commandPayload, intent: { ...commandPayload.intent, payload: { mode: 'sa\u202Efe', last: 'END-OF-FULL-PAYLOAD' } } };
    h.get.mockResolvedValue({ ...commandProposal, payload: JSON.stringify(hidden), rationale: 'fine\u200Bhere' });
    show('/approvals/command-delivery/proposal-17');
    const pre = await screen.findByText(/END-OF-FULL-PAYLOAD/, { selector: 'pre' });
    expect(pre.textContent).toContain(String.raw`sa\u202Efe`);
    expect(pre.textContent).not.toContain('\u202E');
    expect(screen.getByText(String.raw`fine\u200Bhere`)).toBeTruthy();
    expect(screen.getAllByText(/invisible formatting characters/).length).toBe(2);
  });
  it('keeps the old token-only detail route on alarms', async () => {
    show(); await screen.findByText(proposal.rationale!);
    expect(h.get).toHaveBeenCalledExactlyOnceWith('proposal-17');
    expect(screen.getByText('Clear alarms')).toBeTruthy();
  });
  it('preserves exact large integers and decimal precision in the reviewed JSON', async () => {
    const payload = '{"v":1,"intent":{"deviceToken":"pump-1","command":"reset","payloadPresent":true,"payload":{"precise":9007199254740993,"decimal":1.10}},"effective":' + JSON.stringify(commandPayload.effective) + '}';
    h.get.mockResolvedValue({ ...commandProposal, payload });
    show('/approvals/command-delivery/proposal-17');
    const content = await screen.findByText(/9007199254740993/, { selector: 'pre' });
    expect(content.textContent).toContain('"precise": 9007199254740993');
    expect(content.textContent).toContain('"decimal": 1.10');
  });
  it('disables decisions when the stored command snapshot has an unsupported version', async () => {
    h.get.mockResolvedValue({ ...commandProposal, payload: JSON.stringify({ ...commandPayload, v: 2 }) });
    show('/approvals/command-delivery/proposal-17');
    await screen.findByText(/stored command snapshot is unavailable/);
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(true);
  });
  it('links an executed command proposal to the device command history', async () => {
    h.get.mockResolvedValue({ ...commandProposal, state: 'EXECUTED', resultRef: 'command-42' });
    show('/approvals/command-delivery/proposal-17');
    const link = await screen.findByRole('link', { name: 'View command command-42 in device history' });
    expect(link.getAttribute('href')).toBe('/devices/pump-1?tab=commands#command-command-42');
  });
  it('lets an unscoped command reader review commands without alarm approver standing', async () => {
    h.authorities = ['command:read'];
    h.access.mockResolvedValue({ instanceEnabled: true, canApprove: false, canApproveKinds: ['COMMAND_SEND'], mayConfirmOwn: true });
    h.get.mockResolvedValue(commandProposal);
    show('/approvals/command-delivery/proposal-17');
    await screen.findByText(commandPayload.effective.definition);
    expect(h.policy).not.toHaveBeenCalled();
    expect(h.get).toHaveBeenCalledWith('command-delivery', 'proposal-17');
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
  });
});

describe.each(['/approvals/proposals', '/approvals/proposal-17'])('session changes on %s', path => {
  it.each(['tenant', 'username', 'identityToken'] as const)('clears proposals and refetches when %s changes', async field => {
    const { refreshAuth } = show(path);
    await screen.findByText(proposal.rationale!);
    const policyCalls = h.policy.mock.calls.length;
    const read = path === '/approvals/proposals' ? h.list : h.get;
    expect(read).toHaveBeenCalledTimes(1);

    let resolve!: (value: AgentProposal) => void;
    const pending = new Promise<AgentProposal>(r => { resolve = r; });
    h.get.mockReturnValueOnce(pending);
    h.list.mockReturnValueOnce(pending.then(p => ({ results: [p], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } })));
    h[field] = `${h[field]}-changed`;
    refreshAuth();

    expect(screen.queryByText(proposal.rationale!)).toBeNull();
    await waitFor(() => expect(h.policy.mock.calls.length).toBeGreaterThan(policyCalls));
    await waitFor(() => expect(read).toHaveBeenCalledTimes(2));
    expect(screen.queryByText(proposal.rationale!)).toBeNull();

    await act(async () => resolve({ ...proposal, rationale: 'Proposal from the new session' }));
    await screen.findByText('Proposal from the new session');
    expect(screen.queryByText(proposal.rationale!)).toBeNull();
  });
});

async function verifyStepUp() {
  fireEvent.click(screen.getByRole('button', { name: 'Verify code' }));
  const dialog = await screen.findByRole('dialog');
  fireEvent.change(within(dialog).getByLabelText('Authenticator code'), { target: { value: '123456' } });
  fireEvent.click(within(dialog).getByRole('button', { name: 'Verify code' }));
}

describe('proposal decisions', () => {
  it.each(['ALARM_ACK', 'ALARM_CLEAR'] as const)('warns that final approval carries out %s as the approver', async kind => {
    h.get.mockResolvedValue({ ...proposal, kind });
    show();
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain(kind === 'ALARM_ACK' ? 'acknowledge these 2 alarms' : 'clear these 2 alarms');
    expect(dialog.textContent).toContain('Approving will carry out the action');
    expect(dialog.textContent).toContain('as you, the approving person');
    expect(h.approve).not.toHaveBeenCalled();
  });
  it('describes an intermediate approval without claiming execution', async () => {
    h.get.mockResolvedValue({ ...proposal, approvals: [] });
    show();
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain('2 targets with impact NORMAL');
    expect(dialog.textContent).not.toContain('final approval');
  });
  it('shows success for EXECUTED and refreshes to the execution result and approvers', async () => {
    const executed = { ...proposal, state: 'EXECUTED' as const, decidedBy: 'carol',
      approvals: [...proposal.approvals, { principal: 'carol', approvedAt: '2026-11-10T11:00:00Z' }] };
    h.approve.mockResolvedValue(executed);
    h.get.mockResolvedValueOnce(proposal).mockResolvedValue(executed);
    show(); await approve();
    await waitFor(() => expect(h.toast).toHaveBeenCalledWith('Action carried out successfully.'));
    await screen.findByText('Executed');
    expect(screen.getByText('Action carried out: Clear alarms (2 alarms).')).toBeTruthy();
    expect(screen.getByText('carol')).toBeTruthy();
    expect(screen.getByText(/carol approved at/)).toBeTruthy();
    expect(h.get).toHaveBeenCalledTimes(2);
  });
  it.each(['DEPENDENCY_CHANGED', 'KIND_REFUSED_BY_POLICY', 'TENANT_ACTUATION_OFF', 'INSTANCE_ACTUATION_OFF', 'OPERATOR_SUSPENDED', 'NO_PUBLISHED_POLICY', 'FUTURE_REASON'])('explains REFUSED with %s and refreshes without a success toast', async reason => {
    const refused = { ...proposal, state: 'REFUSED' as const, reasons: [reason], decidedBy: 'carol' };
    h.approve.mockResolvedValue(refused);
    h.get.mockResolvedValueOnce(proposal).mockResolvedValue(refused);
    show(); await approve();
    await screen.findByText('Refused');
    expect(screen.getByRole('status').textContent).toContain('Nothing was changed');
    expect(screen.getByRole('status').textContent).toContain(reason);
    expect(h.toast).toHaveBeenCalledWith(expect.stringContaining('Nothing was changed'), 'info');
    expect(h.toast).not.toHaveBeenCalledWith('Approval recorded.');
    expect(h.get).toHaveBeenCalledTimes(2);
  });
  it('explains CONCURRENT_APPROVAL and refreshes', async () => {
    h.approve.mockRejectedValue(serverError('CONCURRENT_APPROVAL'));
    show(); await approve();
    expect((await screen.findByRole('status')).textContent).toContain('Someone else is approving');
    expect(h.toast).toHaveBeenCalledWith(expect.stringContaining('Someone else is approving'), 'info');
    await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));
  });
  it('approves exactly the loaded and displayed digest and refetches', async () => {
    show();
    await screen.findByText(proposal.digest); // once: a second copy would make this throw
    expect(screen.getByText(proposal.payload).textContent).toBe(proposal.payload);
    expect(screen.getByText('alarm-9').tagName).toBe('LI');
    await approve();
    await waitFor(() => expect(h.approve).toHaveBeenCalledExactlyOnceWith('device-management', 'proposal-17', proposal.digest, { approvalsSeen: proposal.approvals.length, requiredSeen: proposal.requiredApprovals }));
    await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));
  });
  it('falls back to sign-in only when step-up is unavailable and saves the detail return path', async () => {
    h.stepUp.mockRejectedValue(new GraphQLRequestError('unavailable', 503));
    h.approve.mockRejectedValue(serverError('STEP_UP_REQUIRED'));
    show(); await approve();
    await screen.findByText('This action needs a fresh second factor');
    await verifyStepUp();
    fireEvent.click(await screen.findByRole('button', { name: 'Sign in again' }));
    expect(h.logout).toHaveBeenCalledTimes(1);
    expect(consumeStepUpReturn()).toBe('/approvals/proposal-17');
  });
  it('verifies in the dialog, stays signed in and lets the user retry the approval', async () => {
    h.approve.mockRejectedValueOnce(serverError('STEP_UP_REQUIRED'));
    show(); await approve();
    await screen.findByText('This action needs a fresh second factor');
    expect(screen.queryByRole('button', { name: 'Sign in again' })).toBeNull();
    await verifyStepUp();
    await screen.findByText('Second factor verified. Retry your action.');
    expect(h.stepUp).toHaveBeenCalledExactlyOnceWith('123456');
    expect(h.logout).not.toHaveBeenCalled();
    await approve();
    await waitFor(() => expect(h.approve).toHaveBeenCalledTimes(2));
  });
  it('shows a wrong-code error without offering sign-in or ending the session', async () => {
    h.approve.mockRejectedValue(serverError('STEP_UP_REQUIRED'));
    h.stepUp.mockRejectedValue(new GraphQLRequestError('invalid code', 200, [{ message: 'invalid code' }]));
    show(); await approve();
    await screen.findByText('This action needs a fresh second factor');
    await verifyStepUp();
    expect((await screen.findByRole('alert')).textContent).toContain('Code not accepted');
    expect(screen.queryByRole('button', { name: 'Sign in again' })).toBeNull();
    expect(h.logout).not.toHaveBeenCalled();
    expect((screen.getByLabelText('Authenticator code') as HTMLInputElement).value).toBe('');
  });
  it('offers sign-in when the server schema does not have stepUp', async () => {
    h.approve.mockRejectedValue(serverError('STEP_UP_REQUIRED'));
    h.stepUp.mockRejectedValue(new GraphQLRequestError('Cannot query field "stepUp" on type "Mutation".', 200,
      [{ message: 'Cannot query field "stepUp" on type "Mutation".' }]));
    show(); await approve();
    await screen.findByText('This action needs a fresh second factor');
    await verifyStepUp();
    await screen.findByRole('button', { name: 'Sign in again' });
    expect(h.logout).not.toHaveBeenCalled();
  });
  it('rejects with the exact note and refetches the proposal', async () => {
    show(); fireEvent.click(await screen.findByRole('button', { name: 'Reject' }));
    fireEvent.change(screen.getByLabelText('Rejection note (optional)'), { target: { value: 'Leave these alarms visible.' } });
    fireEvent.click(screen.getByRole('button', { name: 'Submit rejection' }));
    await waitFor(() => expect(h.reject).toHaveBeenCalledExactlyOnceWith('proposal-17', 'Leave these alarms visible.'));
    await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));
  });
  it('limits rejection notes by UTF-8 bytes rather than characters', async () => {
    show(); fireEvent.click(await screen.findByRole('button', { name: 'Reject' }));
    fireEvent.change(screen.getByLabelText('Rejection note (optional)'), { target: { value: '\u00e9'.repeat(257) } });
    expect((screen.getByRole('button', { name: 'Submit rejection' }) as HTMLButtonElement).disabled).toBe(true);
    expect(h.reject).not.toHaveBeenCalled();
    expect(screen.getByRole('alert').textContent).toBe('The note must be at most 512 bytes.');
  });
  it('treats execution unavailability as information and refetches', async () => {
    h.approve.mockRejectedValue(serverError('EXECUTION_NOT_AVAILABLE'));
    show(); await approve();
    await screen.findByRole('status');
    expect(h.toast).toHaveBeenCalledWith(expect.stringContaining('It was not recorded'), 'info');
    await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));
  });
  it('disables both decisions while a refetch is unresolved, retaining the display', async () => {
    let resolve!: (p: AgentProposal) => void;
    h.get.mockResolvedValueOnce(proposal).mockImplementationOnce(() => new Promise<AgentProposal>(r => { resolve = r; }));
    show(); await approve();
    await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));
    expect(screen.getByText(proposal.digest)).toBeTruthy();
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(true);
    await act(async () => resolve({ ...proposal, state: 'EXECUTED' }));
    await screen.findByText('Executed');
    expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
  });
  it('renders the agent rationale as text without creating a link', async () => {
    show(); const rationale = await screen.findByText(proposal.rationale!);
    expect(rationale.querySelector('a')).toBeNull();
    expect(rationale.textContent).toBe(proposal.rationale);
  });
});

describe('inbox and kill switch', () => {
  it.each(['EXECUTED', 'REFUSED'] as const)('shows %s with the approvers, deciding person and result in the inbox', async state => {
    h.list.mockResolvedValue({ results: [{ ...proposal, state, reasons: ['DEPENDENCY_CHANGED'], decidedBy: 'carol' }],
      pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } });
    show('/approvals/proposals');
    await screen.findByRole('link', { name: 'agent-7' });
    const row = screen.getByRole('row', { name: /agent-7/ });
    expect(row.textContent).toContain(state === 'EXECUTED' ? 'Executed' : 'Refused');
    expect(row.textContent).toContain('bob approved at');
    expect(row.textContent).toContain('Decided by carol');
    expect(row.textContent).toContain(state === 'EXECUTED' ? 'Action carried out: Clear alarms (2 alarms).' : 'Nothing was changed');
  });
  it('confirms turning off, sends false without step-up, then refetches policy', async () => {
    show('/approvals/proposals');
    fireEvent.click(await screen.findByRole('button', { name: 'Turn agent actions off' }));
    const dialog = await screen.findByRole('dialog');
    expect(h.setActuation).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Turn agent actions off' }));
    await waitFor(() => expect(h.setActuation).toHaveBeenCalledExactlyOnceWith(false));
    await screen.findByRole('button', { name: 'Turn agent actions back on' });
    await waitFor(() => expect(h.list).toHaveBeenCalledTimes(2));
    expect(h.policy).toHaveBeenCalledTimes(3);
    expect(screen.queryByText('This action needs a fresh second factor')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Sign in again' })).toBeNull();
  });
  it('turning on with STEP_UP_REQUIRED falls back for an SSO session and returns to the inbox', async () => {
    h.stepUp.mockRejectedValue(serverError('STEP_UP_SSO'));
    policy.actuationOff = true;
    h.setActuation.mockRejectedValue(serverError('STEP_UP_REQUIRED'));
    show('/approvals/proposals');
    fireEvent.click(await screen.findByRole('button', { name: 'Turn agent actions back on' }));
    await screen.findByText('This action needs a fresh second factor');
    expect(h.setActuation).toHaveBeenCalledExactlyOnceWith(true);
    await verifyStepUp();
    fireEvent.click(await screen.findByRole('button', { name: 'Sign in again' }));
    expect(consumeStepUpReturn()).toBe('/approvals/proposals'); expect(h.logout).toHaveBeenCalledTimes(1);
  });
  it('never queries proposals when the instance is disabled', async () => {
    policy.instanceEnabled = false;
    show('/approvals/proposals');
    await screen.findByText('Agent actions are not enabled on this instance.');
    expect(h.policy).toHaveBeenCalledTimes(1); expect(h.list).not.toHaveBeenCalled();
    expect(h.get).not.toHaveBeenCalled();
  });
  it('refuses direct detail access when the instance is disabled', async () => {
    policy.instanceEnabled = false; show();
    await screen.findByText('Agent actions are not enabled on this instance.');
    expect(h.get).not.toHaveBeenCalled();
  });
  it.each(['/approvals/proposals', '/approvals/proposal-17'])('refuses %s without agent:admin before any API call', async path => {
    h.authorities = ['alarm:read']; h.access.mockResolvedValue({ instanceEnabled: true, canApprove: false, canApproveKinds: ['COMMAND_SEND'], mayConfirmOwn: true }); show(path);
    await screen.findByText('You are not authorized to review agent proposals.');
    expect(h.policy).not.toHaveBeenCalled(); expect(h.list).not.toHaveBeenCalled(); expect(h.get).not.toHaveBeenCalled();
  });
  it('queries pending proposals and links to the detail with untrusted text kept plain', async () => {
    show('/approvals/proposals');
    const link = await screen.findByRole('link', { name: 'agent-7' });
    expect(link.getAttribute('href')).toBe('/approvals/proposal-17');
    expect(h.list).toHaveBeenCalledExactlyOnceWith({ pageNumber: 1, pageSize: 25, state: 'PROPOSED' });
    expect(screen.getByText('Acting for cat')).toBeTruthy(); expect(screen.getByText('Unverified client')).toBeTruthy();
    expect(screen.getByText('1 / 2')).toBeTruthy();
    expect(screen.getByText(proposal.rationale!).querySelector('a')).toBeNull();
  });
});

describe('a proposal made through the assistant', () => {
  const asked = { ...proposal, kind: 'ALARM_ACK' as const, proposerPrincipal: 'ann', proposerClient: 'devicechain-console-assistant', clientAttested: true, requiredApprovals: 1, approvals: [] };
  const button = () => screen.findByRole('button', { name: 'Approve' }) as Promise<HTMLButtonElement>;
  // With the policy that lets a person confirm their own agent, and when it is not known whether it does.
  it.each([true, null])('is never the proposer\'s to approve (own confirmation: %s)', async mayConfirmOwn => {
    h.get.mockResolvedValue(asked);
    h.access.mockResolvedValue({ instanceEnabled: true, canApprove: true, canApproveKinds: ['ALARM_ACK'], mayConfirmOwn });
    show();
    expect((await screen.findByRole('note')).textContent).toContain('another person must approve it');
    expect((await button()).disabled).toBe(true);
    expect(screen.getByText('Console assistant')).toBeTruthy();
    expect(screen.getByText('devicechain-console-assistant')).toBeTruthy();
    expect(screen.getByText('Acting for ann')).toBeTruthy();
  });
  it('can be approved by another eligible person', async () => {
    h.get.mockResolvedValue({ ...asked, proposerPrincipal: 'bob' });
    show();
    await waitFor(async () => expect((await button()).disabled).toBe(false));
    expect(screen.getByText('Acting for bob')).toBeTruthy();
    expect(screen.queryByRole('note')).toBeNull();
  });
});

describe('approver inbox visibility', () => {
  it('loads proposals for an approver without agent:admin, without policy or kill switch', async () => {
    h.authorities = ['alarm:write', 'alarm:read'];
    h.access.mockResolvedValue({ instanceEnabled: true, canApprove: true, canApproveKinds: ['ALARM_ACK', 'ALARM_CLEAR', 'COMMAND_SEND', 'BULK_CHANGE', 'INTENT_PUBLISH'], mayConfirmOwn: true });
    show('/approvals/proposals');
    await screen.findByText(proposal.rationale!);
    expect(h.list).toHaveBeenCalledTimes(1);
    expect(h.access).toHaveBeenCalledTimes(1);
    expect(h.policy).not.toHaveBeenCalled();
    expect(screen.queryByRole('button', { name: 'Turn agent actions off' })).toBeNull();
  });
  it.each([false, true])('refuses a non-approver or disabled instance (%s)', async disabled => {
    h.authorities = ['alarm:write'];
    h.access.mockResolvedValue({ instanceEnabled: !disabled, canApprove: disabled });
    show('/approvals/proposals');
    await waitFor(() => expect(h.access).toHaveBeenCalledTimes(1));
    await screen.findByText('You are not authorized to review agent proposals.');
    expect(h.list).not.toHaveBeenCalled();
    expect(h.policy).not.toHaveBeenCalled();
  });
 });
