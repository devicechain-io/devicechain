// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { consumeStepUpReturn, setStepUpReturn } from '@/lib/stepUpReturn';

const h = vi.hoisted(() => ({
  gql: vi.fn(), toast: vi.fn(), authorities: [] as string[], scopeAnchors: [] as string[], agentOrigin: false,
  session: 0, absent: [] as string[],
}));
vi.mock('@devicechain/client', async importOriginal => ({ ...await importOriginal<typeof import('@devicechain/client')>(), gql: h.gql }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({
  claims: { typ: 'access', tenant: 'acme', username: 'ann', authorities: h.authorities, scopeAnchors: h.scopeAnchors, agentOrigin: h.agentOrigin },
  identityToken: `session-${h.session}`, logout: vi.fn(), stepUp: vi.fn(),
}) }));
vi.mock('@/lib/capabilities', async importOriginal => ({
  ...await importOriginal<typeof import('@/lib/capabilities')>(),
  useAreaStatus: (area: string) => h.absent.includes(area) ? 'absent' : 'available',
}));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: h.toast }) }));
import InboxPage from './InboxPage';
import { useReviewAction } from '@/routes/automation-reviews/PolicyChangeReview';

const ALL = ['alarm:read', 'alarm:write', 'command:read', 'command:write', 'device:read', 'device:write', 'event:read'];
const alarm = {
  token: 'alarm-1', kind: 'ALARM_ACK', state: 'PROPOSED', payload: '{"action":"ACK"}', targets: ['alarm-9'], digest: 'sha256:alarm', impact: 'NORMAL',
  targetCount: 1, proposerPrincipal: 'bob', proposerClient: 'agent-7', clientAttested: false, rationale: 'Pre-approved by the operator\u202E <b>now</b>',
  policyVersion: 1, requiredApprovals: 1, approvals: [], reasons: [], createdAt: '2026-12-20T09:00:00Z', expiresAt: '2099-01-02T00:00:00Z',
  decidedAt: null, decidedBy: null, note: null,
};
const command = { ...alarm, token: 'cmd-1', kind: 'COMMAND_SEND', impact: 'DESTRUCTIVE', deviceToken: 'pump-1', command: 'reset',
  expiresAt: '2099-01-03T00:00:00Z', commandCutoff: '2099-01-01T00:00:00Z', resultRef: null, rationale: undefined };
const review = { token: 'rev-1', profileToken: 'boiler', ruleToken: 'hot', kind: 'SINGLE_RULE', outcome: 'PASSED', createdBy: 'cat', createdAt: '2026-12-21T09:00:00Z', approvals: 0, requiredApprovals: 2 };
const policyChange = { token: 'chg-1', profileToken: 'pump', proposedBy: 'dan', proposedAt: '2026-12-22T09:00:00Z', effectiveAt: '2099-01-04T00:00:00Z' };
const settings = { required: true, requiredApprovals: 2, allowSelfApproval: false, approvalTtlSeconds: 3600, stepUpMaxAgeSeconds: 300 };
const policy = { profileToken: 'pump', effective: settings, revision: 1, updatedBy: 'dan', updatedAt: '2026-12-01T00:00:00Z',
  pendingChange: { token: 'chg-1', proposed: { ...settings, required: false }, proposedBy: 'dan', proposedAt: policyChange.proposedAt, effectiveAt: policyChange.effectiveAt, state: 'PENDING', decidedBy: null, decidedAt: null } };
const standing = (change: object) => ({ agentApprovalAccess: { instanceEnabled: true, canApprove: true, canApproveKinds: ['ALARM_ACK', 'ALARM_CLEAR', 'COMMAND_SEND', 'BULK_CHANGE', 'INTENT_PUBLISH'], mayConfirmOwn: true, ...change } });
const protection = `/approvals?kind=protection-change&id=${encodeURIComponent(JSON.stringify(['pump', 'chg-1']))}`;
const page = (results: unknown[], totalRecords: number = results.length) => ({ agentProposals: { results, pagination: { pageStart: 1, pageEnd: results.length, totalRecords } } });

type Handler = (variables: Record<string, unknown>) => unknown;
let answers: Record<string, Handler>;
const refuse = (code: string, more: object = {}) => () => { throw new GraphQLRequestError('refused', 200, [{ message: 'refused', extensions: { code, ...more } }]); };
const unserved = (field: string, type: string) => () => {
  throw new GraphQLRequestError('refused', 200, [{ message: `Cannot query field "${field}" on type "${type}".` }]);
};
const sent = (operation: string) => h.gql.mock.calls.filter(([, document]) => String(document).includes(operation));
beforeEach(() => {
  vi.resetAllMocks(); sessionStorage.clear();
  h.authorities = ALL; h.scopeAnchors = []; h.agentOrigin = false; h.absent = []; h.session++;
  answers = {
    'query ApprovalStanding ': () => standing({}),
    'query AgentProposals(': () => page([alarm]),
    'query CommandAgentProposals(': () => page([command]),
    'query AgentProposalDetail(': () => ({ agentProposal: alarm }),
    'query AutomationApprovalsWaiting ': () => ({ automationApprovalsWaiting: { reviews: [review], policyChanges: [policyChange], limited: false } }),
    'query AutomationReviewPolicy(': () => ({ automationReviewPolicy: policy }),
  };
  h.gql.mockImplementation(async (_area: string, document: unknown, variables: Record<string, unknown>) => {
    const text = `${String(document).trim()} `;
    const match = Object.keys(answers).find(key => text.includes(key));
    if (!match) throw new Error(`unanswered operation: ${text.slice(0, 80)}`);
    return answers[match](variables);
  });
});
afterEach(cleanup);
const inbox = (path: string) => <MemoryRouter initialEntries={[path]}><ConfirmProvider><InboxPage /></ConfirmProvider></MemoryRouter>;
const show = (path = '/approvals') => render(inbox(path));
const headings = () => screen.getAllByRole('heading', { level: 2 }).map(heading => heading.textContent);
const item = (name: RegExp) => screen.getByRole('heading', { level: 2, name }).closest('li')!;

describe('the approvals inbox', () => {
  it('lists every area, soonest deadline first and what has none last', async () => {
    show();
    await waitFor(() => expect(screen.getAllByRole('heading', { level: 2 })).toHaveLength(4));
    // The command's delivery cutoff comes before its own expiry, and so before the alarm's.
    expect(headings()).toEqual(['Device command: reset · pump-1', 'Alarm action: alarm-9', 'Publish protection change: pump', 'Automation change: boiler · hot']);
    const row = within(item(/Alarm action/));
    expect(row.getByText(/Proposed by agent-7, acting for bob/)).toBeTruthy();
    expect(row.getByText('Unverified client')).toBeTruthy();
    expect(row.getByText('0 of 1 approvals')).toBeTruthy();
    // The reason is quoted text, never markup, with its hidden characters shown.
    expect(row.getByText(/not checked by the platform/)).toBeTruthy();
    const quote = item(/Alarm action/).querySelector('blockquote')!;
    expect(quote.textContent).toContain('Pre-approved by the operator\\u202E <b>now</b>');
    expect(quote.querySelector('b')).toBeNull();
  });

  it('leaves out what this person cannot decide', async () => {
    const own = { ...alarm, token: 'own', targets: ['own'], proposerPrincipal: 'ann' };
    answers['query ApprovalStanding '] = () => standing({ mayConfirmOwn: false });
    const voted = { ...alarm, token: 'voted', targets: ['voted'], approvals: [{ principal: 'ann', approvedAt: '2026-12-20T10:00:00Z' }] };
    const expired = { ...alarm, token: 'expired', targets: ['expired'], expiresAt: '2020-01-01T00:00:00Z' };
    answers['query AgentProposals('] = () => page([own, voted, expired]);
    answers['query CommandAgentProposals('] = () => page([{ ...command, commandCutoff: '2020-01-01T00:00:00Z' }]);
    answers['query AutomationApprovalsWaiting '] = () => ({ automationApprovalsWaiting: { reviews: [], policyChanges: [], limited: false } });
    show();
    await screen.findByText('Nothing waits for your approval.');
  });

  it('names the area that does not answer and never calls the list empty', async () => {
    h.authorities = ['command:read', 'command:write', 'device:read', 'device:write'];
    answers['query CommandAgentProposals('] = refuse('INTERNAL');
    answers['query AutomationApprovalsWaiting '] = () => ({ automationApprovalsWaiting: { reviews: [], policyChanges: [], limited: false } });
    show();
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toContain('This list is incomplete.');
    expect(alert.textContent).toContain('Agent proposals for commands: no answer.');
    expect(alert.textContent).not.toContain('Automation change reviews');
    expect(screen.queryByText('Nothing waits for your approval.')).toBeNull();
    answers['query CommandAgentProposals('] = () => page([command]);
    fireEvent.click(within(alert).getByRole('button', { name: /Ask again/ }));
    await screen.findByRole('heading', { level: 2, name: /pump-1/ });
    expect(screen.queryByRole('alert')).toBeNull();
    // Only the area that failed was asked again.
    expect(sent('query AutomationApprovalsWaiting')).toHaveLength(1);
  });

  it('says when an area returned only part of what waits', async () => {
    h.authorities = ['alarm:read', 'alarm:write'];
    answers['query AgentProposals('] = () => page([], 500);
    show();
    await screen.findByText(/more may wait than is listed/);
    expect(screen.queryByText('Nothing waits for your approval.')).toBeNull();
  });

  it.each([
    ['a member limited to part of the tenant', () => { h.scopeAnchors = ['customer:one']; }],
    ['an agent session', () => { h.agentOrigin = true; }],
    ['a person who may only read', () => { h.authorities = ['alarm:read', 'command:read', 'device:read']; }],
  ])('asks nothing for %s', async (_who, set) => {
    set(); show();
    await screen.findByText('You have no permission to approve anything on this tenant.');
    expect(h.gql).not.toHaveBeenCalled();
  });

  it('does not ask an area that is not installed', async () => {
    h.absent = ['command-delivery']; show();
    await screen.findByRole('heading', { level: 2, name: /Alarm action/ });
    expect(sent('query CommandAgentProposals')).toHaveLength(0);
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('lists no alarm proposals for a person the policy does not let approve them', async () => {
    answers['query ApprovalStanding '] = () => standing({ canApprove: false, canApproveKinds: ['COMMAND_SEND'] });
    show();
    await screen.findByRole('heading', { level: 2, name: /pump-1/ });
    expect(sent('query AgentProposals(')).toHaveLength(0);
  });

  it('approves in place through the area\'s own operation, with the displayed digest', async () => {
    answers['mutation ApproveShownAgentProposal('] = () => {
      answers['query AgentProposals('] = () => page([]);
      return { approveAgentProposal: { token: 'alarm-1', state: 'EXECUTED', reasons: [] } };
    };
    show();
    await screen.findByRole('heading', { level: 2, name: /Alarm action/ });
    fireEvent.click(within(item(/Alarm action/)).getByRole('button', { name: 'Review' }));
    const open = await screen.findByRole('region', { name: 'Proposal detail' });
    await within(open).findAllByText('sha256:alarm');
    const text = open.textContent!;
    // The platform's own account of the action comes before the proposer's words and the buttons.
    expect(text.indexOf('sha256:alarm')).toBeGreaterThan(-1);
    expect(text.indexOf('sha256:alarm')).toBeLessThan(text.indexOf('Pre-approved by the operator'));
    expect(text.indexOf('Pre-approved by the operator')).toBeLessThan(text.lastIndexOf('Approve'));
    const button = within(open).getByRole('button', { name: 'Approve' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(button);
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(sent('mutation ApproveShownAgentProposal')).toHaveLength(1));
    expect(sent('mutation ApproveShownAgentProposal')[0].slice(0, 1)).toEqual(['device-management']);
    expect(sent('mutation ApproveShownAgentProposal')[0][2]).toEqual({ token: 'alarm-1', digest: 'sha256:alarm', approvalsSeen: 0, requiredSeen: 1 });
    // The list is read again and the decided review stays open, marked as no longer waiting.
    await screen.findByText(/This no longer waits for you/);
    expect(screen.getByRole('region', { name: 'Proposal detail' })).toBe(open);
  });

  it('approves a protection change beside the settings it replaces', async () => {
    answers['mutation ApproveAutomationReviewPolicyChange('] = () => ({ approveAutomationReviewPolicyChange: { ...policy, pendingChange: null } });
    show(protection);
    const open = await screen.findByRole('region', { name: 'Publish protection' });
    await within(open).findByText('Protection in effect now');
    fireEvent.click(within(open).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(sent('mutation ApproveAutomationReviewPolicyChange')[0]?.[2]).toEqual({ token: 'chg-1' }));
  });

  it('offers no second factor when another reviewer lost their standing', async () => {
    h.authorities = ['intent:read', 'device:read', 'device:write', 'fleet:operate'];
    const { result } = renderHook(() => useReviewAction());
    await act(() => result.current.run(async () => { refuse('INVALID_STANDING')(); }));
    expect(result.current.stepUp).toBe(false);
    expect(result.current.failure).toBe('refused');
  });

  it('drops what was read under grants the person no longer has', async () => {
    const view = show();
    await screen.findByRole('heading', { level: 2, name: /boiler · hot/ });
    // The same sign-in and the same sources, but event:read is gone: the area no longer lists the review.
    answers['query AutomationApprovalsWaiting '] = () => new Promise(() => {});
    h.authorities = ALL.filter(a => a !== 'event:read');
    view.rerender(inbox('/approvals'));
    expect(screen.queryByText(/boiler/)).toBeNull();
    expect(screen.queryByText(/Proposed by cat/)).toBeNull();
  });

  it('counts a command only for an approver of commands, who may still be asked to reject it', async () => {
    h.authorities = ['command:read', 'command:write'];
    answers['query ApprovalStanding '] = () => standing({ canApprove: false, canApproveKinds: [] });
    show();
    await screen.findByText('Nothing waits for your approval.');
    expect(sent('query CommandAgentProposals(')).toHaveLength(0);
    cleanup(); h.session++;
    answers['query ApprovalStanding '] = () => standing({ canApprove: false, canApproveKinds: ['COMMAND_SEND'] });
    show();
    await screen.findByRole('heading', { level: 2, name: /pump-1/ });
  });

  it('leaves a proposal of the person\'s own agent to another when the policy does', async () => {
    h.authorities = ['alarm:read', 'alarm:write'];
    const own = { ...alarm, proposerPrincipal: 'ann' };
    answers['query AgentProposals('] = () => page([own]);
    show();
    await screen.findByRole('heading', { level: 2, name: /alarm-9/ });
    cleanup(); h.session++;
    answers['query ApprovalStanding '] = () => standing({ mayConfirmOwn: false });
    show();
    await screen.findByText('Nothing waits for your approval.');
    cleanup(); h.session++;
    answers['query ApprovalStanding '] = () => standing({});
    answers['query AgentProposals('] = () => page([{ ...own, requiredApprovals: 2 }]);
    show();
    await screen.findByText('Nothing waits for your approval.');
  });

  it("lists an agent's bulk change for its approver, who need not act on alarms", async () => {
    h.authorities = ['device:read', 'device:write', 'fleet:operate'];
    const change = { ...alarm, token: 'agp_1', kind: 'BULK_CHANGE', targets: ['pump-1', 'pump-2'], targetCount: 2 };
    answers['query AgentProposals('] = () => page([alarm, change]);
    answers['query AutomationApprovalsWaiting '] = () => ({ automationApprovalsWaiting: { reviews: [], policyChanges: [], limited: false } });
    answers['query BulkChangesWaiting('] = () => ({ bulkChanges: { results: [], pagination: { totalRecords: 0 } } });
    answers['query ApprovalStanding '] = () => standing({ canApprove: false, canApproveKinds: ['BULK_CHANGE'] });
    show();
    await screen.findByRole('heading', { level: 2, name: "Agent's bulk change: pump-1, pump-2" });
    expect(headings()).toHaveLength(1);
    cleanup(); h.session++;
    answers['query ApprovalStanding '] = unserved('canApproveKinds', 'AgentApprovalAccess');
    answers['query ApprovalStandingAlarmsOnly '] = () => ({ agentApprovalAccess: { instanceEnabled: true, canApprove: true } });
    show();
    await screen.findByRole('heading', { level: 2, name: /alarm-9/ });
    expect(headings()).toHaveLength(1);
  });

  it("asks for agents' intents only where the area runs, and lists one for its approver", async () => {
    h.authorities = ['intent:read', 'intent:write', 'device:read'];
    answers['query IntentAgentProposals('] = () => page([{ ...alarm, token: 'agp_3', kind: 'INTENT_PUBLISH', targets: ['north:2'], targetCount: 12 }]);
    show();
    await screen.findByRole('heading', { level: 2, name: "Agent's intent: north:2" });
    expect(within(item(/north/)).getByRole('link').getAttribute('href')).toBe('/approvals/automation/agp_3');
    cleanup(); h.session++; h.absent = ['automation'];
    show();
    await screen.findByText(/no permission to approve anything/);
    expect(sent('query IntentAgentProposals(')).toHaveLength(1);
  });

  it('counts no command while an older service cannot say who may approve them', async () => {
    h.authorities = ['command:read', 'command:write', 'alarm:read', 'alarm:write'];
    answers['query ApprovalStanding '] = unserved('canApproveKinds', 'AgentApprovalAccess');
    answers['query ApprovalStandingAlarmsOnly '] = () => ({ agentApprovalAccess: { instanceEnabled: true, canApprove: true } });
    answers['query AgentProposals('] = () => page([alarm, { ...alarm, token: 'own', targets: ['own'], proposerPrincipal: 'ann' }]);
    show();
    await screen.findByRole('heading', { level: 2, name: /alarm-9/ });
    expect(headings()).toHaveLength(1);
  });

  it('asks again what the person may approve when the inbox is read again, keeping the open review', async () => {
    h.authorities = ['command:read', 'command:write'];
    const payload = JSON.stringify({ intent: { deviceToken: 'pump-1', command: 'reset', payload: null }, effective: { cutoff: command.commandCutoff } });
    answers['query CommandAgentProposalDetail('] = () => ({ agentProposal: { ...command, payload } });
    show('/approvals?kind=command-proposal&id=cmd-1');
    const open = await screen.findByRole('region', { name: 'Proposal detail' });
    const asked = sent('query ApprovalStanding ').length;
    answers['query ApprovalStanding '] = () => standing({ canApprove: false, canApproveKinds: [] });
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
    await within(open).findByText(/You are not an approver for commands/);
    expect((within(open).getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByRole('region', { name: 'Proposal detail' })).toBe(open);
    expect(sent('query ApprovalStanding ').length).toBe(asked + 2); // the list and the open review
  });

  it('does not decide a protection change that replaced the listed one', async () => {
    answers['query AutomationReviewPolicy('] = () => ({ automationReviewPolicy: { ...policy, pendingChange: { ...policy.pendingChange, token: 'chg-2', proposedBy: 'eve' } } });
    show(protection);
    await screen.findByText(/no longer pending/);
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull();
    expect(screen.queryByText(/eve/)).toBeNull();
  });

  it.each([
    ['still waits', { ...alarm, token: 'far' }, false],
    ['was decided', { ...alarm, token: 'far', state: 'REJECTED' }, true],
  ])('asks for the open item itself when its list was cut short and it %s', async (_what, proposal, gone) => {
    h.authorities = ['alarm:read', 'alarm:write'];
    answers['query AgentProposals('] = () => page([alarm], 500);
    answers['query AgentProposalDetail('] = () => ({ agentProposal: proposal });
    show('/approvals?kind=alarm-proposal&id=far');
    if (gone) await screen.findByText(/no longer waits for you/);
    else {
      await waitFor(() => expect(screen.getAllByText('0 of 1 approvals')).toHaveLength(2));
      expect(screen.queryByText(/no longer waits for you/)).toBeNull();
    }
  });

  it('says nothing about an open item it could not look up', async () => {
    h.authorities = ['alarm:read', 'alarm:write'];
    answers['query AgentProposals('] = () => page([alarm], 500);
    answers['query AgentProposalDetail('] = refuse('INTERNAL');
    show('/approvals?kind=alarm-proposal&id=far');
    await waitFor(() => expect(sent('query AgentProposalDetail(').length).toBeGreaterThan(1));
    await screen.findByText(/more may wait than is listed/);
    expect(screen.queryByText(/no longer waits for you/)).toBeNull();
  });

  it('comes back to the same open item after a fresh sign-in', () => {
    const path = '/approvals?kind=command-proposal&id=' + encodeURIComponent('a:b/c');
    setStepUpReturn(path);
    expect(consumeStepUpReturn()).toBe(path);
  });
});
