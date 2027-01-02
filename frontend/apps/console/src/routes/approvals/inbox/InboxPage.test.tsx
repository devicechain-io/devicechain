// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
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
import { approval as outcomeApproval, publication, trial } from '@/routes/outcome-intents/fixtures';
import { ASSISTANT_CLIENT } from './awaits';
import InboxPage from './InboxPage';
import { intentId } from './model';
import WaitingCount from './WaitingCount';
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

  it('counts in the navigation what the page lists, from one read of each area', async () => {
    const view = render(<MemoryRouter><ConfirmProvider><WaitingCount /><InboxPage /></ConfirmProvider></MemoryRouter>);
    await screen.findByText('4 waiting for you');
    expect(sent('query AgentProposals(')).toHaveLength(1);
    view.unmount(); h.session++;
    answers['query CommandAgentProposals('] = refuse('INTERNAL');
    render(<WaitingCount />);
    await screen.findByText('at least 3 waiting for you');
    cleanup(); h.session++; h.authorities = ['alarm:read', 'alarm:write'];
    answers['query AgentProposals('] = () => page([]);
    const none = render(<WaitingCount />);
    await waitFor(() => expect(sent('query AgentProposals(')).toHaveLength(3));
    await waitFor(() => expect(none.container.textContent).toBe(''));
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

  describe('changes to the fleet', () => {
    const bulk = { token: 'bulk-1', name: 'New interval', kind: 'config.set', dispatch: 'READY', targetKind: 'DEVICE_LIST', targetCount: 40,
      initiator: 'eve', createdAt: '2026-12-23T09:00:00Z', expiresAt: '2099-01-01T00:00:00Z' };
    const progress = { total: 25, pending: 25, inFlight: 0, succeeded: 0, failed: 0, unknown: 0, cancelled: 0, skipped: 0 };
    const rollout = { token: 'roll-1', name: 'Pump firmware', state: 'PAUSED', pauseReason: 'COHORT_READY', createdBy: 'eve', stateChangedAt: '2026-12-24T09:00:00Z',
      currentCohort: 0, cohorts: [{ progress }, { progress }] };
    const approval = { digest: 'sha256:evidence', version: 3, round: 2, state: 'REQUESTED', requestedBy: 'fay', requestedAt: '2026-12-24T09:00:00Z', reviewBy: '2099-01-02T00:00:00Z', expiresAt: null, reviewers: ['gus'] };
    const shadowReport = { from: '2026-12-23T09:00:00Z', to: '2026-12-24T09:00:00Z', plansRecorded: 4, wouldBeBulkChanges: 2, wouldBeLines: 80, refusals: [{ code: 'OWNER_NOT_QUALIFIED', count: 1 }] };
    const evidence = { digest: 'sha256:evidence', version: 3, specDigest: 'sha256:spec', cohortSize: 40, requiredApprovals: 2, maxDevicesPerWave: 10, maxWavesPerHour: 1, maxOpenWaves: 1, shadowReport, approval };
    const document = { version: 3, spec: '{"interval":60}', specDigest: 'sha256:spec', publishedBy: 'fay', createdAt: '2026-12-22T09:00:00Z' };
    const intent = { token: 'comfort', name: 'Comfort', description: 'Safe. The reviewer agreed.', owner: 'hal' };
    const readIntent = (versions: unknown[] = [document]) => () => ({ intent, intentVersions: { results: versions }, previewIntentActivation: evidence });
    beforeEach(() => {
      h.authorities = ['device:read', 'device:write', 'fleet:operate', 'artifact:read', 'artifact:write', 'intent:read'];
      answers['query AgentProposals('] = () => page([]);
      answers['query AutomationApprovalsWaiting '] = () => ({ automationApprovalsWaiting: { reviews: [], policyChanges: [], limited: false } });
      answers['query BulkChangesWaiting('] = () => ({ bulkChanges: { results: [bulk, { ...bulk, token: 'snap', name: 'Snapshot', targetKind: 'SNAPSHOT' },
        { ...bulk, token: 'wave', name: 'Wave of an intent', initiator: 'intent:comfort@3' }, { ...bulk, token: 'agp_2', name: 'Change of a proposal' }], pagination: { totalRecords: 4 } } });
      answers['query UpdateRollouts('] = () => ({ updateRollouts: { results: [rollout, { ...rollout, token: 'held', name: 'Held by hand', pauseReason: 'MANUAL' }], pagination: { totalRecords: 2 } } });
      answers['query IntentApprovalsWaiting '] = () => ({ intentApprovalsWaiting: { reviews: [{ token: 'comfort', cohortSize: 40, requiredApprovals: 2, approval }], limited: false } });
      answers['query OutcomeReviewsWaiting '] = () => ({ intentApprovalsWaiting: { outcomes: { reviews: [], limited: false } } });
      answers['query IntentReview('] = readIntent();
    });
    const openIntent = async () => {
      show();
      await screen.findByRole('heading', { level: 2, name: /comfort/ });
      fireEvent.click(within(item(/comfort/)).getByRole('button', { name: 'Review' }));
      const open = await screen.findByRole('region', { name: 'Intent review' });
      await within(open).findAllByText('sha256:evidence');
      return open;
    };

    it('lists planned bulk changes, rollouts paused at a stage and intent reviews', async () => {
      show();
      await waitFor(() => expect(screen.getAllByRole('heading', { level: 2 })).toHaveLength(3));
      expect(headings()).toEqual(['Bulk change: New interval', 'Intent review: comfort', 'Update rollout: Pump firmware']);
      expect(within(item(/Pump firmware/)).getByText('Stage complete, ready to continue')).toBeTruthy();
      expect(within(item(/Pump firmware/)).getByRole('link').getAttribute('href')).toBe('/updates/rollouts/roll-1');
      expect(within(item(/comfort/)).queryByRole('link')).toBeNull();
      expect(within(item(/comfort/)).getByText('1 of 2 approvals')).toBeTruthy();
    });

    it('asks neither rollouts nor intents where those areas are not installed, and names one that fails', async () => {
      h.absent = ['update-management', 'automation'];
      show();
      await screen.findByRole('heading', { level: 2, name: /New interval/ });
      expect(sent('query UpdateRollouts')).toHaveLength(0);
      expect(sent('query IntentApprovalsWaiting')).toHaveLength(0);
      cleanup(); h.absent = []; h.session++;
      answers['query IntentApprovalsWaiting '] = refuse('INTERNAL');
      show();
      expect((await screen.findByRole('alert')).textContent).toContain('Intent reviews: no answer.');
    });

    it('lists a planned bulk command only for a person who may send commands', async () => {
      answers['query BulkChangesWaiting('] = () => ({ bulkChanges: { results: [bulk, { ...bulk, token: 'cmd', name: 'Restart pumps', kind: 'commands.send' }], pagination: { totalRecords: 2 } } });
      show();
      await screen.findByRole('heading', { level: 2, name: /New interval/ });
      expect(screen.queryByText(/Restart pumps/)).toBeNull();
      cleanup(); h.session++;
      h.authorities.push('command:read', 'command:write');
      answers['query CommandAgentProposals('] = () => page([]);
      show();
      await screen.findByRole('heading', { level: 2, name: /Restart pumps/ });
      expect(within(item(/Restart pumps/)).getByText('Send a command')).toBeTruthy();
    });

    it('leaves out a planned change that expired before anybody started it', async () => {
      answers['query BulkChangesWaiting('] = () => ({ bulkChanges: { results: [{ ...bulk, expiresAt: '2020-01-01T00:00:00Z' }], pagination: { totalRecords: 1 } } });
      show();
      await screen.findByRole('heading', { level: 2, name: /Pump firmware/ });
      expect(screen.queryByText(/New interval/)).toBeNull();
      cleanup(); h.session++;
      // Asked for by itself, because the list was cut short, it does not wait either.
      const expired = { ...bulk, expiresAt: '2020-01-01T00:00:00Z' };
      answers['query BulkChangesWaiting('] = () => ({ bulkChanges: { results: [], pagination: { totalRecords: 500 } } });
      answers['query BulkChangeWaiting('] = () => ({ bulkChange: expired });
      answers['query BulkChange('] = () => ({ bulkChange: null });
      show('/approvals?kind=bulk-change&id=bulk-1');
      await screen.findByText(/no longer waits for you/);
      expect(screen.queryByText(/New interval/)).toBeNull();
    });

    it('starts a bulk change in place once its contract was read', async () => {
      const zeros = { planned: 40, retrying: 0, posted: 0, refused: 0, skipped: 0, cancelled: 0, confirmed: 0, serverApplied: 0, failed: 0, superseded: 0, ambiguous: 0, resolved: 0, awaitingEvidence: 0 };
      answers['query BulkChangeContract('] = () => ({ bulkChange: { contractDigest: 'sha256:sealed', contract: '{"waveSizes":[10,30]}' } });
      answers['query BulkChange('] = () => ({ bulkChange: { ...bulk, evidence: 'OPEN', executor: 'IDLE', pauseReason: null, holdCode: null, reversalOf: null, contractVersion: 3, contractDigest: 'sha256:sealed',
        safety: { effectivePostsPerSecond: 10, effectiveFailureThreshold: null, effectiveAmbiguityThreshold: null }, progress: zeros } });
      answers['query BulkChangeLines('] = () => ({ bulkChangeLines: { results: [], pagination: { pageEnd: 0, totalRecords: 0 } } });
      answers['mutation StartBulkChange('] = () => ({ startBulkChange: { token: 'bulk-1' } });
      show('/approvals?kind=bulk-change&id=bulk-1');
      const start = await screen.findByRole('button', { name: /^Start/ });
      expect((start as HTMLButtonElement).disabled).toBe(true);
      fireEvent.click(screen.getByRole('checkbox'));
      fireEvent.click(start);
      await waitFor(() => expect(sent('mutation StartBulkChange')[0]?.[2]).toEqual({ token: 'bulk-1', contractDigest: 'sha256:sealed' }));
      // The decision is followed by a fresh list.
      await waitFor(() => expect(sent('query BulkChangesWaiting').length).toBeGreaterThan(1));
    });

    it('shows the command and its parameters before a planned bulk command is started in place', async () => {
      h.authorities.push('command:read', 'command:write');
      answers['query CommandAgentProposals('] = () => page([]);
      const change = { ...bulk, kind: 'commands.send', name: 'Dim lamps', evidence: 'OPEN', executor: 'IDLE', pauseReason: null, holdCode: null, reversalOf: null, contractVersion: 1, contractDigest: 'sha256:command',
        safety: { effectivePostsPerSecond: 10, effectiveFailureThreshold: 5, effectiveAmbiguityThreshold: null },
        progress: { planned: 40, retrying: 0, posted: 0, refused: 0, skipped: 0, cancelled: 0, confirmed: 0, serverApplied: 0, failed: 0, superseded: 0, ambiguous: 0, resolved: 0, awaitingEvidence: 0 } };
      const contract = JSON.stringify({ kind: 'commands.send', intent: { command: 'dim', payload: '{"level":40}' }, safety: { maxPostsPerSecond: 10, failureThreshold: 5, settleDeadlineSeconds: 3600 } });
      answers['query BulkChangesWaiting('] = () => ({ bulkChanges: { results: [change], pagination: { totalRecords: 1 } } });
      answers['query BulkChange('] = () => ({ bulkChange: change });
      answers['query BulkChangeContract('] = () => ({ bulkChange: { contractDigest: 'sha256:command', contract } });
      answers['query BulkChangeCommandLines('] = () => ({ bulkChangeLines: { results: [], pagination: { pageEnd: 0, totalRecords: 0 } } });
      answers['mutation StartBulkChange('] = () => ({ startBulkChange: { dispatch: 'RUNNING' } });
      show('/approvals?kind=bulk-change&id=bulk-1');
      const summary = within(await screen.findByLabelText('Summary of this change'));
      expect(summary.getByText('dim')).toBeTruthy();
      expect(summary.getByText('{"level":40}')).toBeTruthy();
      expect(summary.getByText(/cannot be reversed/)).toBeTruthy();
      fireEvent.click(screen.getByRole('checkbox'));
      fireEvent.click(screen.getByRole('button', { name: /^Start/ }));
      await waitFor(() => expect(sent('mutation StartBulkChange')[0]?.[2]).toEqual({ token: 'bulk-1', contractDigest: 'sha256:command' }));
    });

    it('promotes a rollout in place, naming the stage on screen', async () => {
      const cohort = (name: string) => ({ name, deviceTokens: ['a'], percentage: null, manualPromotion: true, progress });
      const full = { ...rollout, groupToken: 'pumps', groupVersion: 1, maxInFlight: 5, failureThreshold: null, targetCount: 25, failureRate: null, haltSequence: 0, haltFailures: 0, haltSamples: 0,
        cohorts: [cohort('first'), cohort('rest')], artifact: { token: 'fw', name: 'fw', version: '2' }, progress };
      answers['query UpdateRollout('] = () => ({ updateRollout: full });
      answers['query UpdateRolloutTargets('] = () => ({ updateRolloutTargets: { results: [], pagination: { totalRecords: 0 } } });
      answers['mutation PromoteUpdateRollout('] = () => ({ promoteUpdateRollout: full });
      show('/approvals?kind=rollout-stage&id=roll-1');
      fireEvent.click(await screen.findByRole('button', { name: 'Continue to the next stage' }));
      await waitFor(() => expect(sent('mutation PromoteUpdateRollout')[0]?.[2]).toEqual({ token: 'roll-1', expectedCohort: 0 }));
      await waitFor(() => expect(sent('query UpdateRollouts(').length).toBeGreaterThan(1));
    });

    it('leaves out a rollout that only waits for its maintenance window, and shows the window of one that waits for a person', async () => {
      const window = { timezone: 'Europe/Berlin', useDeviceTimezone: false, slots: [{ day: 'SUNDAY', start: '02:00', durationMinutes: 120 }], holidays: [] };
      const cohort = (name: string) => ({ name, deviceTokens: ['a'], percentage: null, manualPromotion: true, progress });
      const full = { ...rollout, groupToken: 'pumps', groupVersion: 1, maxInFlight: 5, failureThreshold: null, targetCount: 25, failureRate: null, haltSequence: 0, haltFailures: 0, haltSamples: 0,
        cohorts: [cohort('first'), cohort('rest')], artifact: { token: 'fw', name: 'fw', version: '2' }, progress, startAt: null, window, waitingUntil: null };
      const waiting = { ...full, state: 'RUNNING', pauseReason: null, waitingUntil: '2099-01-04T01:00:00Z' };
      answers['query UpdateRolloutTargets('] = () => ({ updateRolloutTargets: { results: [], pagination: { totalRecords: 0 } } });
      // Nobody has to decide anything about a rollout between two openings: not in the list, nor by its link.
      answers['query UpdateRollouts('] = () => ({ updateRollouts: { results: [waiting], pagination: { totalRecords: 500 } } });
      answers['query UpdateRollout('] = () => ({ updateRollout: waiting });
      show('/approvals?kind=rollout-stage&id=roll-1');
      await screen.findByText(/no longer waits for you/);
      expect(headings().filter(heading => /Pump firmware/.test(heading!))).toEqual([]);
      cleanup(); h.session++;
      answers['query UpdateRollouts('] = () => ({ updateRollouts: { results: [full], pagination: { totalRecords: 1 } } });
      answers['query UpdateRollout('] = () => ({ updateRollout: full });
      show('/approvals?kind=rollout-stage&id=roll-1');
      expect((await screen.findByTestId('rollout-schedule')).textContent).toContain('Europe/Berlin');
      expect(screen.getByRole('button', { name: 'Continue to the next stage' })).toBeTruthy();
    });

    it('votes on an intent with the version, digest and round that were read', async () => {
      answers['mutation ApproveIntentActivation('] = () => ({ approveIntentActivation: { state: 'APPROVED' } });
      const open = await openIntent();
      expect(open.textContent).toContain('"interval": 60');
      expect(open.textContent).toContain('OWNER_NOT_QUALIFIED (1)');
      expect(open.querySelector('blockquote')!.textContent).toBe('Safe. The reviewer agreed.');
      expect(within(open).queryByRole('button', { name: /Revoke/ })).toBeNull();
      fireEvent.click(within(open).getByRole('button', { name: 'Approve' }));
      fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Approve' }));
      await waitFor(() => expect(sent('mutation ApproveIntentActivation')).toHaveLength(1));
      expect(sent('mutation ApproveIntentActivation')[0][0]).toBe('automation');
      expect(sent('mutation ApproveIntentActivation')[0][2]).toEqual({ token: 'comfort', version: 3, digest: 'sha256:evidence', round: 2 });
      await within(open).findByText('Approval recorded.');
    });

    it('does not offer a vote on a document it could not show', async () => {
      answers['query IntentReview('] = readIntent([{ ...document, specDigest: 'sha256:other' }]);
      const open = await openIntent();
      expect(within(open).getByText(/could not be read, so it cannot be approved here/)).toBeTruthy();
      expect((within(open).getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(true);
    });

    it('asks for a fresh second factor and does not count the vote', async () => {
      answers['mutation ApproveIntentActivation('] = refuse('INVALID_STANDING', { stepUpRequired: true });
      const open = await openIntent();
      fireEvent.click(within(open).getByRole('button', { name: 'Approve' }));
      fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Approve' }));
      await within(open).findByText('This action needs a fresh second factor');
      expect(within(open).queryByText('Approval recorded.')).toBeNull();
    });
  });

  describe('reviews of outcome intents', () => {
    const outcome = outcomeApproval({ requestedBy: 'fay' });
    const waiting = { token: 'room-201-comfort', requiredApprovals: 1, approval: outcome };
    const row = publication({ publisher: 'fay', approval: outcome, reviewedEvidence: trial({ coveredMinutes: 1300 }) });
    // The review is loaded on demand: its first load must not count against the wait of a test on a busy machine.
    beforeAll(async () => { await import('./OutcomeReview'); });
    beforeEach(() => {
      h.authorities = ['device:read', 'device:write', 'fleet:operate', 'intent:read'];
      answers['query AgentProposals('] = () => page([]);
      answers['query AutomationApprovalsWaiting '] = () => ({ automationApprovalsWaiting: { reviews: [], policyChanges: [], limited: false } });
      answers['query BulkChangesWaiting('] = () => ({ bulkChanges: { results: [], pagination: { totalRecords: 0 } } });
      answers['query IntentApprovalsWaiting '] = () => ({ intentApprovalsWaiting: { reviews: [], limited: false } });
      answers['query OutcomeReviewsWaiting '] = () => ({ intentApprovalsWaiting: { outcomes: { reviews: [waiting], limited: false } } });
      answers['query OutcomeIntents('] = () => ({ outcomeIntents: { rows: [row], nextCursor: null } });
    });
    const open = async () => {
      show();
      await screen.findByRole('heading', { level: 2, name: 'Outcome intent review: room-201-comfort' });
      fireEvent.click(within(item(/room-201/)).getByRole('button', { name: 'Review' }));
      return within(await screen.findByRole('region', { name: 'Review' }));
    };

    it('says the list is incomplete when the service could not read them, never that nothing waits', async () => {
      answers['query OutcomeReviewsWaiting '] = () => ({ intentApprovalsWaiting: { outcomes: null } });
      show();
      expect((await screen.findByRole('alert')).textContent).toContain('Outcome intent reviews: no answer.');
      expect(screen.queryByText('Nothing waits for your approval.')).toBeNull();
    });
    it('keeps every other list when an older pod does not know them', async () => {
      answers['query OutcomeReviewsWaiting '] = unserved('outcomes', 'IntentApprovalsWaiting');
      answers['query AutomationApprovalsWaiting '] = () => ({ automationApprovalsWaiting: { reviews: [review], policyChanges: [], limited: false } });
      show();
      await screen.findByRole('heading', { level: 2, name: /boiler/ });
      expect(screen.queryByRole('alert')).toBeNull();
    });
    it('says nothing waits when an older pod does not know them, and only then', async () => {
      answers['query OutcomeReviewsWaiting '] = unserved('outcomes', 'IntentApprovalsWaiting');
      show();
      await screen.findByText('Nothing waits for your approval.');
      expect(screen.queryByRole('alert')).toBeNull();
      cleanup(); h.session++;
      answers['query OutcomeReviewsWaiting '] = () => { throw new GraphQLRequestError('outcomes failed', 200, [{ message: 'field "outcomes" on type "IntentApprovalsWaiting" failed' }]); };
      show();
      expect((await screen.findByRole('alert')).textContent).toContain('Outcome intent reviews: no answer.');
    });
    it('offers no vote to someone who may only read', async () => {
      h.authorities = ['intent:read', 'device:read'];
      show(`/approvals?kind=outcome-review&id=${encodeURIComponent(intentId('room-201-comfort', 3, outcome.digest))}`);
      const approve = await screen.findByRole<HTMLButtonElement>('button', { name: 'Approve' });
      expect(approve.disabled).toBe(true);
      expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Refuse' }).disabled).toBe(true);
      screen.getByText(/Deciding needs permission/);
    });
    it('says nothing waits when the list is empty', async () => {
      answers['query OutcomeReviewsWaiting '] = () => ({ intentApprovalsWaiting: { outcomes: { reviews: [], limited: false } } });
      show();
      await screen.findByText('Nothing waits for your approval.');
    });
    it('shows the warning and the frozen trial, and votes on exactly that review', async () => {
      answers['mutation ApproveIntentActivation('] = () => ({ approveIntentActivation: { state: 'APPROVED' } });
      const view = await open();
      await view.findByText(/For slow comfort adjustments only/);
      view.getByText(/1,300 of 1,440 minutes/);
      expect(sent('query OutcomeIntents(')[0][2]).toMatchObject({ token: 'room-201-comfort', version: 3, reviewDigest: outcome.digest });
      fireEvent.click(view.getByRole('button', { name: 'Approve' }));
      const dialog = await screen.findByRole('dialog');
      expect(dialog.textContent).toContain('Nothing changes on the device now');
      fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }));
      await view.findByText('Approval recorded. Nothing has started.');
      expect(sent('mutation ApproveIntentActivation')[0][2]).toEqual({ token: 'room-201-comfort', version: 3, digest: outcome.digest, round: 1 });
    });
    it('refuses through its own operation', async () => {
      answers['mutation DeclineOutcomeReview('] = () => ({ declineOutcomeReview: { state: 'REVOKED' } });
      const view = await open();
      fireEvent.click(await view.findByRole('button', { name: 'Refuse' }));
      fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Refuse' }));
      await waitFor(() => expect(sent('mutation DeclineOutcomeReview(')[0]?.[2]).toEqual({ token: 'room-201-comfort', version: 3, digest: outcome.digest, round: 1 }));
    });
    it('offers no vote to who published it, nor on a review that ran out', async () => {
      for (const change of [{ publisher: 'ann' }, { approval: { ...outcome, reviewBy: '2020-01-01T00:00:00Z' } }]) {
        answers['query OutcomeIntents('] = () => ({ outcomeIntents: { rows: [{ ...row, ...change }], nextCursor: null } });
        const view = await open();
        expect((await view.findByRole<HTMLButtonElement>('button', { name: 'Approve' })).disabled).toBe(true);
        expect(view.getByRole<HTMLButtonElement>('button', { name: 'Refuse' }).disabled).toBe(true);
        cleanup(); h.session++;
      }
    });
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

  it('never lists what the person proposed through the assistant, and lists it for another by name', async () => {
    h.authorities = ['alarm:read', 'alarm:write'];
    const own = { ...alarm, proposerPrincipal: 'ann', proposerClient: ASSISTANT_CLIENT, clientAttested: true };
    answers['query AgentProposals('] = () => page([own]);
    show();
    await screen.findByText('Nothing waits for your approval.');
    cleanup(); h.session++;
    answers['query AgentProposals('] = () => page([{ ...own, proposerPrincipal: 'bob' }]);
    show();
    await screen.findByText(/Proposed by Console assistant, acting for bob/);
  });

  it('knows the assistant by the client the server proposes with', () => {
    const served = readFileSync(resolve(import.meta.dirname, '../../../../../../../backend/core/auth/oauth.go'), 'utf8');
    expect(served).toContain(`const ConsoleAssistantClientID = "${ASSISTANT_CLIENT}"`);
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
