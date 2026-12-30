// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { HOSTILE, answer, openView, said } from './host';

const LINK = 'https://iot.example.com/approvals/p-1';
/** What the host says the assistant asked for. It is never shown and never sent. */
const typed = { action: 'ack', alarmTokens: ['typed-1'], requestId: 'from-the-model', rationale: 'typed', dryRun: true };
/** What the server says it checked, whole, as the arguments that would store it. */
const checked = { action: 'clear', alarmTokens: ['a1', 'a2'], requestId: 'KEY', rationale: 'repaired', expectedDigest: 'd1', dryRun: false };
const submit = (args: unknown = checked, tool = 'propose_alarm_action') =>
  ({ tool, untrusted: { arguments: said(typeof args === 'string' ? args : JSON.stringify(args), 'agent') } });
const dryRun = (over: object = {}) => answer({
  status: 'DRY_RUN', verdict: 'APPROVE', requiredApprovals: 2, reasons: [], digest: 'd1', targetCount: 2, preview: [], submit: submit(), ...over,
});
const proposal = (over: object = {}) => ({
  token: 'p-1', kind: 'ALARM_CLEAR', state: 'PROPOSED', targets: ['a1', 'a2'], digest: 'd1', impact: 'NORMAL', targetCount: 2,
  requiredApprovals: 2, approvals: [], reasons: [], createdAt: '2026-12-24T10:00:00Z', expiresAt: '2026-12-24T11:00:00Z', reviewUrl: LINK, ...over,
});
const sent = answer({ status: 'PENDING_APPROVAL', verdict: 'APPROVE', requiredApprovals: 2, reasons: [], digest: 'd1', targetCount: 2, preview: [], proposal: proposal() });
const open = (result: object, args: object = typed, options = {}) => openView('proposal-review', result, args, options);
const badge = (view: Awaited<ReturnType<typeof open>>) => view.document.querySelector('.badge')!.textContent;

describe('proposal review view', () => {
  it('sends nothing by itself, and only what the server checked, once for two clicks', async () => {
    const view = await open(dryRun(), typed, { answers: { propose_alarm_action: sent } });
    expect(badge(view)).toBe('Not sent');
    expect(view.calls()).toEqual([]);
    expect(view.text()).toContain('Clear alarms');
    expect(view.text()).toContain('a1, a2');
    expect(view.text()).not.toContain('typed');
    await view.click('Submit for approval');
    await view.click('Submit for approval');
    expect(view.calls()).toEqual([{ name: 'propose_alarm_action', arguments: checked }]);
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
    expect((await open(dryRun({ submit: submit(checked, 'approve_proposal') }))).buttons()).toEqual([]);
    for (const view of [await open(dryRun(), typed, { capabilities: {} }), await open(dryRun({ submit: submit('not JSON') })), await open(dryRun({ submit: undefined }))]) {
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

  it('opens nothing but this server\'s console, whatever a host puts in the answer', async () => {
    const foreign = ['https://evil.example/approvals/p-1', 'https://iot.example.com.evil.example/approvals/p-1', 'http://iot.example.com/approvals/p-1'];
    for (const reviewUrl of foreign) {
      const view = await open(answer(proposal({ reviewUrl })));
      expect(view.buttons()).toEqual(['Check status']);
      expect(view.text()).not.toContain('evil');
    }
    const unknown = await open(answer(proposal()), {}, { edit: (html: string) => html.replace(/data-console="[^"]*"/, 'data-console=""') });
    expect(unknown.buttons()).toEqual(['Check status']);
  });

  it('shows every target and the whole value, and says how long it is', async () => {
    const alarmTokens = Array.from({ length: 100 }, (_, i) => `alarm-${i}`);
    const many = await open(dryRun({ targetCount: 100, submit: submit({ ...checked, alarmTokens }) }));
    for (const token of alarmTokens) expect(many.text()).toContain(token);
    expect(many.text()).toContain('Alarms (100)');
    const payload = JSON.stringify({ note: 'x'.repeat(60000), end: 'THE END' });
    const args = { deviceToken: 'pump-1', name: 'setRate', payload, expiresAt: '2026-12-24T12:30:00Z', requestId: 'KEY', expectedDigest: 'd1', later: { field: 7 }, dryRun: false };
    const long = await open(dryRun({ targetCount: 1, preview: {}, submit: submit(args, 'propose_command') }));
    for (const part of ['THE END', `${payload.length} characters`, 'pump-1', 'setRate', '24 Dec 2026', '12:30', 'later', '"field": 7']) expect(long.text()).toContain(part);
    const stored = await open(answer(proposal({ targets: alarmTokens, targetCount: 101,
      untrusted: { payload: said(payload, 'agent'), otherTargets: [said('odd one')] } })), {});
    for (const part of ['alarm-99', 'odd one', 'THE END']) expect(stored.text()).toContain(part);
  });

  it('shows the values of a stored command, not the record they are kept in', async () => {
    const record = (payload: string, over = '') =>
      `{"v":1,"intent":{"deviceToken":"pump-1","command":"setRate","payload":${payload},"payloadPresent":true${over}},"effective":{"incarnation":"77","definition":"d"}}`;
    const values = async (payload: string, kind = 'COMMAND_SEND') => {
      const view = await open(answer(proposal({ kind, untrusted: { payload: said(payload, 'agent') } })), {});
      const term = [...view.document.querySelectorAll('dt')].find((n) => n.textContent!.startsWith('Values'));
      return term?.nextElementSibling?.textContent;
    };
    // A number JSON.parse would round, a nested "payload", and brackets inside text.
    for (const payload of ['{"id":12345678901234567890,"payload":[1.50]}', '{"note":"} \\"payload\\": {"}', '7', '"on"', '[]', 'null']) {
      expect(await values(record(payload))).toBe(payload);
    }
    expect(await values(record('null').replace('"payloadPresent":true', '"payloadPresent":false'))).toBeUndefined();
    // What this view does not know is shown whole.
    for (const whole of ['{"rate":5}', 'not JSON', '{"intent":{"payload":{"rate":5}}}', '{"intent":null}']) {
      expect((await values(whole))!.replace(/\s/g, '')).toContain(whole.replace(/\s/g, ''));
    }
    expect((await values(record('7'), 'SOMETHING_NEW'))!).toContain('incarnation');
  });

  it('offers no submission that is not bound to the check on screen', async () => {
    for (const expectedDigest of [undefined, '', null, 'd2']) {
      const view = await open(dryRun({ submit: submit({ ...checked, expectedDigest }) }));
      expect(view.buttons()).toEqual([]);
      expect(view.text()).toContain('this changed since it was checked; run the check again');
    }
    const unsaid = await open(dryRun({ digest: '', submit: submit({ ...checked, expectedDigest: '' }) }));
    expect(unsaid.buttons()).toEqual([]);
  });

  it('keeps the spaces of a short value, and shows those at its ends', async () => {
    const view = await open(dryRun({ submit: submit({ ...checked, rationale: ' A  B ' }) }));
    const value = [...view.document.querySelectorAll('dd bdi')].find((n) => n.textContent!.includes('A  B'))!;
    expect(value.textContent).toBe(' A  B ');
    expect([...value.querySelectorAll('.edge')].map((n) => n.textContent)).toEqual([' ', ' ']);
    expect(view.document.defaultView!.getComputedStyle(value).whiteSpace).toBe('pre-wrap');
    await view.click('Submit for approval');
    expect(view.calls()[0]!.arguments).toMatchObject({ rationale: ' A  B ' });
  });

  it('shows what was refused from the server\'s preview, not from the request', async () => {
    const preview = [{ alarmToken: 'a1', hidesLiveCondition: false }];
    const view = await open(dryRun({ verdict: 'REFUSE', targetCount: 1, preview, submit: undefined }));
    expect(view.text()).toContain('a1');
    expect(view.text()).not.toContain('typed');
  });

  it('says why a submission was refused in words, and keeps the offer', async () => {
    const text = 'device-management graphql error: {"untrusted":{"message":{"value":"this changed since it was checked; run the check again","source":"device-reported"}}}';
    const view = await open(dryRun(), typed, { answers: { propose_alarm_action: { isError: true, content: [{ type: 'text', text }] } } });
    await view.click('Submit for approval');
    await view.answerCalls();
    expect(view.document.querySelector('[role=alert]')!.textContent).toBe('this changed since it was checked; run the check again');
    expect(badge(view)).toBe('Not sent');
  });

  it('shows what an assistant wrote as text, before and after submission', async () => {
    const before = await open(dryRun({ submit: submit({ deviceToken: 'd1', name: HOSTILE, payload: HOSTILE, rationale: HOSTILE, [HOSTILE]: 1 }, 'propose_command') }));
    const untrusted = Object.fromEntries(['name', 'command', 'payload', 'change', 'spec', 'rationale', 'note'].map((k) => [k, said(HOSTILE, 'agent')]));
    const after = await open(answer(proposal({ untrusted })), {});
    expect(before.text().split('<img src=x').length).toBe(5);
    expect(after.text().split('<img src=x').length).toBe(8);
    expect(before.planted() + after.planted()).toBe(0);
  });

  it('draws the plan of a bulk change and the group of an intent', async () => {
    const bulk = await open(dryRun({ plan: { admittedCount: 1, refusedCount: 1, refusals: [{ token: 'd2', code: 'TARGET_NOT_FOUND' }] }, submit: submit({ name: 'Night', kind: 'config.set', configSet: { key: 'setpoint', value: '3' }, deviceTokens: ['d1', 'd2'] }, 'propose_bulk_change') }));
    expect(bulk.text()).toContain('Change devices');
    expect(bulk.text()).toContain('"key": "setpoint"');
    expect(bulk.text()).toContain('1 can be changed, 1 cannot: d2 TARGET_NOT_FOUND');
    const intent = await open(dryRun({ preview: { eligibility: 'ELIGIBLE', memberCount: 12 }, submit: submit({ token: 'i1', name: 'Cold', spec: { key: 'k' } }, 'propose_intent') }));
    expect(intent.text()).toContain('only observes');
    expect(intent.text()).toContain('Devices in the group12');
  });

  it('says when the impact is worked out if the check did not answer it', async () => {
    const change = submit({ name: 'Night', kind: 'config.set', deviceTokens: ['d1'] }, 'propose_bulk_change');
    expect((await open(dryRun({ submit: change }))).text()).toContain('ImpactWorked out on submission');
    expect((await open(dryRun({ preview: { impact: 'DISRUPTIVE' } }))).text()).toContain('Impactdisruptive');
    expect((await open(dryRun({ verdict: 'REFUSE', submit: undefined }))).text()).not.toContain('Impact');
    expect((await open(answer(proposal({ kind: 'BULK_CHANGE' })), {})).text()).toContain('Impactnormal');
  });
});
