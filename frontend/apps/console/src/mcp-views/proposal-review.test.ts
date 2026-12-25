// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { HOSTILE, answer, openView, said } from './host';

const LINK = 'https://iot.example.com/approvals/p-1';
const alarmArgs = { action: 'clear', alarmTokens: ['a1', 'a2'], requestId: 'from-the-model', rationale: 'repaired', dryRun: true };
const dryRun = (over: object = {}) => answer({
  status: 'DRY_RUN', verdict: 'APPROVE', requiredApprovals: 2, reasons: [], digest: 'd1', targetCount: 2, preview: [],
  submit: { tool: 'propose_alarm_action', requestId: 'KEY' }, ...over,
});
const proposal = (over: object = {}) => ({
  token: 'p-1', kind: 'ALARM_CLEAR', state: 'PROPOSED', targets: ['a1', 'a2'], digest: 'd1', impact: 'NORMAL', targetCount: 2,
  requiredApprovals: 2, approvals: [], reasons: [], createdAt: '2026-12-24T10:00:00Z', expiresAt: '2026-12-24T11:00:00Z', reviewUrl: LINK, ...over,
});
const sent = answer({ status: 'PENDING_APPROVAL', verdict: 'APPROVE', requiredApprovals: 2, reasons: [], digest: 'd1', targetCount: 2, preview: [], proposal: proposal() });
const open = (result: object, args: object = alarmArgs, options = {}) => openView('proposal-review', result, args, options);
const badge = (view: Awaited<ReturnType<typeof open>>) => view.document.querySelector('.badge')!.textContent;

describe('proposal review view', () => {
  it('sends nothing by itself, and one request with the server key for two clicks', async () => {
    const view = await open(dryRun(), alarmArgs, { answers: { propose_alarm_action: sent } });
    expect(badge(view)).toBe('Not sent');
    expect(view.calls()).toEqual([]);
    await view.click('Submit for approval');
    await view.click('Submit for approval');
    expect(view.calls()).toEqual([{ name: 'propose_alarm_action', arguments: { ...alarmArgs, requestId: 'KEY', dryRun: false } }]);
    await view.answerCalls();
    expect(badge(view)).toBe('Waiting for approval');
    expect(view.buttons()).toEqual(['Open in console', 'Check status']);
  });

  it('retries a failed submission with the same key', async () => {
    const view = await open(dryRun());
    for (let i = 0; i < 2; i++) {
      await view.click('Submit for approval');
      await view.answerCalls();
      expect(view.text()).toContain('refused');
      expect(badge(view)).toBe('Not sent');
    }
    expect(view.calls().map((c) => (c!.arguments as { requestId: string }).requestId)).toEqual(['KEY', 'KEY']);
  });

  it('never offers to approve or reject, in any state', async () => {
    for (const state of ['PROPOSED', 'EXECUTED', 'REJECTED', 'EXPIRED', 'REFUSED', 'CANCELLED', 'KILLED', 'SOMETHING_NEW']) {
      const view = await open(answer(proposal({ state })), { token: 'p-1' });
      expect(view.buttons()).toEqual(['Open in console', 'Check status']);
    }
  });

  it('offers no submission for a refusal, an unknown tool, or a host that cannot make it', async () => {
    const refused = await open(dryRun({ verdict: 'REFUSE', reasons: ['CLIENT_NOT_ALLOWED'], submit: undefined }));
    expect(badge(refused)).toBe('Not allowed');
    expect(refused.text()).toContain('CLIENT_NOT_ALLOWED');
    expect(refused.buttons()).toEqual([]);
    expect((await open(dryRun({ submit: { tool: 'approve_proposal', requestId: 'KEY' } }))).buttons()).toEqual([]);
    for (const view of [await open(dryRun(), alarmArgs, { capabilities: {} }), await open(dryRun(), {})]) {
      expect(view.buttons()).toEqual([]);
      expect(view.text()).toContain('Ask the assistant to submit it for approval.');
    }
  });

  it('reads the state again from the area that keeps it', async () => {
    const owner = { area: 'command-delivery', token: 'p-1' };
    const view = await open(answer(proposal({ kind: 'COMMAND_SEND', owner })), { token: 'p-1' },
      { answers: { get_proposal: answer(proposal({ kind: 'COMMAND_SEND', owner, state: 'REJECTED' })) } });
    await view.click('Check status');
    expect(view.calls()).toEqual([{ name: 'get_proposal', arguments: { token: 'p-1', area: 'command-delivery' } }]);
    await view.answerCalls();
    expect(badge(view)).toBe('Rejected');
  });

  it('opens the console link through the host, or shows it as text', async () => {
    const view = await open(answer(proposal()), {});
    await view.click('Open in console');
    const asked = view.sent[view.sent.length - 1];
    expect(asked).toMatchObject({ method: 'ui/open-link', params: { url: LINK } });
    await view.deliver({ id: asked.id, error: { code: -32000, message: 'no' } });
    expect(view.text()).toContain(LINK);
    expect((await open(answer(proposal()), {}, { capabilities: { serverTools: {} } })).text()).toContain(LINK);
  });

  it('refuses a link that is not a console approvals page', async () => {
    for (const reviewUrl of ['javascript:alert(1)', 'https://u:p@iot.example.com/approvals/x', 'https://iot.example.com/other', 'data:text/html,x', undefined]) {
      const view = await open(answer(proposal({ reviewUrl })), {});
      expect(view.buttons()).toEqual(['Check status']);
      expect(view.text()).toContain('Open Approvals in the console');
    }
  });

  it('shows what an assistant wrote as text, before and after submission', async () => {
    const before = await open(dryRun({ submit: { tool: 'propose_command', requestId: 'KEY' } }),
      { deviceToken: 'd1', name: HOSTILE, payload: HOSTILE, rationale: HOSTILE });
    const untrusted = Object.fromEntries(['name', 'command', 'payload', 'change', 'spec', 'rationale', 'note'].map((k) => [k, said(HOSTILE, 'agent')]));
    const after = await open(answer(proposal({ untrusted })), {});
    expect(before.text().split('<img src=x').length).toBe(4);
    expect(after.text().split('<img src=x').length).toBe(8);
    expect(before.planted() + after.planted()).toBe(0);
  });

  it('draws the plan of a bulk change and the group of an intent', async () => {
    const bulk = await open(dryRun({ plan: { admittedCount: 1, refusedCount: 1, refusals: [{ token: 'd2', code: 'TARGET_NOT_FOUND' }] }, submit: { tool: 'propose_bulk_change', requestId: 'KEY' } }),
      { name: 'Night', kind: 'config.set', configSet: { key: 'setpoint', value: '3' }, deviceTokens: ['d1', 'd2'] });
    expect(bulk.text()).toContain('Change devices');
    expect(bulk.text()).toContain('"key": "setpoint"');
    expect(bulk.text()).toContain('1 can be changed, 1 cannot: d2 TARGET_NOT_FOUND');
    const intent = await open(dryRun({ preview: { eligibility: 'ELIGIBLE', memberCount: 12 }, submit: { tool: 'propose_intent', requestId: 'KEY' } }), { token: 'i1', name: 'Cold', spec: { key: 'k' } });
    expect(intent.text()).toContain('only observes');
    expect(intent.text()).toContain('Devices in the group12');
  });
});
