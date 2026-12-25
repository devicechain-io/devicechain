// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The card of one proposal: a dry run, a stored proposal, or get_proposal's answer. It can
// submit a dry run for approval and read the state again. It cannot approve or reject; the
// server has no such tool, and people decide in the console.
const SUBMITS = ['propose_alarm_action', 'propose_command', 'propose_bulk_change', 'propose_intent'];
const KINDS = {
  ALARM_ACK: 'Acknowledge alarms', ALARM_CLEAR: 'Clear alarms', COMMAND_SEND: 'Send a command',
  BULK_CHANGE: 'Change devices', INTENT_PUBLISH: 'Publish an intent that only observes',
};
const STATES = {
  PROPOSED: ['warn', 'Waiting for approval', 'Nothing happens until people approve it in the console.'],
  EXECUTED: ['good', 'Approved', 'People approved it and the platform acted on it.'],
  REJECTED: ['bad', 'Rejected', 'People rejected it. Nothing was changed.'],
  EXPIRED: ['unknown', 'Expired', 'Nobody decided in time. Nothing was changed.'],
  REFUSED: ['bad', 'Refused', 'The platform did not accept it. Nothing was changed.'],
  CANCELLED: ['unknown', 'Cancelled', 'Nothing was changed.'],
  KILLED: ['bad', 'Stopped', 'Agent actions were switched off. Nothing was changed.'],
};
const SHOWN_TARGETS = 5;

const kindOf = (proposal, args) => (proposal && proposal.kind)
  || (args.alarmTokens ? (args.action === 'clear' ? 'ALARM_CLEAR' : 'ALARM_ACK')
    : args.deviceTokens ? 'BULK_CHANGE' : args.spec ? 'INTENT_PUBLISH' : args.name ? 'COMMAND_SEND' : '');

// Before it is stored, the text is what the assistant sent; after that, what the platform kept.
const agentText = (value) => (value === undefined || value === null || value === '' ? null
  : { value: typeof value === 'string' ? value : JSON.stringify(value, null, 2), source: 'agent' });

// Only the server writes reviewUrl. The check is for a host that opens whatever it is given.
const safeLink = (value) => {
  try {
    const url = new URL(value);
    return (url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password
      && url.pathname.startsWith('/approvals/') ? url.href : '';
  } catch { return ''; }
};

start((first, args) => {
  let answer = first.token && first.state ? { proposal: first } : first;
  let busy = '';
  let failed = '';
  let showLink = false;
  if (!answer.status && !answer.proposal) return say('This view does not know this answer. Read the text instead.', 'error');

  const act = async (label, focus, work) => {
    if (busy) return;
    [busy, failed] = [label, ''];
    render(focus);
    try { await work(); } catch (error) { failed = error.message; }
    busy = '';
    render(focus);
  };
  const submit = () => act('Submitting…', '#next', async () => {
    const sent = resultData(await callTool(answer.submit.tool, { ...args, requestId: answer.submit.requestId, dryRun: false }));
    if (!sent || !sent.status) throw new Error('The answer cannot be shown here. Ask the assistant for the proposal.');
    answer = sent;
  });
  const check = () => act('Checking…', '#check', async () => {
    const { token, owner } = answer.proposal;
    const fresh = resultData(await callTool('get_proposal', { token, ...(owner ? { area: owner.area } : {}) }));
    if (!fresh || fresh.token !== token) throw new Error('The answer cannot be shown here.');
    answer = { proposal: fresh };
  });
  const open = (url) => act('Opening…', '#next', async () => {
    try { if ((await request('ui/open-link', { url })).isError) showLink = true; } catch { showLink = true; }
  });

  const render = (focus) => {
    const p = answer.proposal;
    const text = (p && p.untrusted) || {};
    const kind = kindOf(p, args);
    const passed = !p && answer.submit && SUBMITS.includes(answer.submit.tool);
    // Without the arguments there is nothing to send, and a host need not pass them on.
    const canSubmit = passed && host.capabilities.serverTools && Object.keys(args).length > 0;
    const [look, word, why] = p ? STATES[p.state] || ['unknown', clean(p.state), '']
      : passed ? ['unknown inferred', 'Not sent', 'Checked only. Nobody can see it until you submit it.']
        : ['bad', 'Not allowed', 'The platform would not accept this proposal. Nothing was stored.'];
    const targets = (p ? p.targets : args.alarmTokens || args.deviceTokens || (args.deviceToken ? [args.deviceToken] : [])) || [];
    const count = answer.targetCount || (p && p.targetCount) || targets.length;
    const reasons = (p ? p.reasons : answer.reasons) || [];
    const preview = answer.preview || {};
    const hiding = Array.isArray(preview) ? preview.filter((a) => a.hidesLiveCondition).length : 0;
    const plan = answer.plan;
    const bulk = args.configSet || args.facetsSet || args.devicesSetEnabled || args.groupsMembership;
    const approvals = p ? `${p.approvals.length} of ${p.requiredApprovals}` : answer.requiredApprovals ? String(answer.requiredApprovals) : '';
    const expires = p ? p.expiresAt : answer.expiresAt;
    const link = p && p.reviewUrl ? safeLink(p.reviewUrl) : '';
    const linkText = link && (showLink || !host.capabilities.openLinks);
    const row = (name, ...value) => (value.flat(Infinity).some((v) => v || v === 0) ? [el('dt', null, name), el('dd', null, ...value)] : null);
    const block = (marked) => marked && el('pre', { tabindex: '0' }, said(marked, 4000));
    root.replaceChildren();
    fill(root, null, [
      heading(KINDS[kind] || `Proposal ${clean(kind)}`),
      el('p', null, el('span', { class: `badge ${look}` }, word)), why && el('p', { class: 'muted' }, why),
      hiding > 0 && el('p', { class: 'warn' }, `The condition is still active on ${hiding} of these alarms. Clearing hides it.`),
      el('dl', null,
        row('Name', said(text.name || (kind === 'BULK_CHANGE' || kind === 'INTENT_PUBLISH' ? agentText(args.name) : null))),
        row('Command', said(text.command || (kind === 'COMMAND_SEND' ? agentText(args.name) : null))),
        row('Values', block(text.payload || agentText(args.payload))),
        row('Change', block(text.change || agentText(bulk))),
        row('Intent', block(text.spec || agentText(args.spec))),
        row(count === 1 ? 'Target' : `Targets (${count})`, targets.slice(0, SHOWN_TARGETS).map((t) => clean(t, 128)).join(', '),
          targets.length > SHOWN_TARGETS && ` and ${targets.length - SHOWN_TARGETS} more`),
        plan && row('Plan', `${plan.admittedCount} can be changed, ${plan.refusedCount} cannot`,
          plan.refusals.length > 0 && `: ${plan.refusals.slice(0, SHOWN_TARGETS).map((r) => `${clean(r.token, 128)} ${clean(r.code)}`).join(', ')}`),
        typeof preview.memberCount === 'number' && row('Devices in the group', String(preview.memberCount)),
        row('Impact', clean((p && p.impact) || preview.impact || '').toLowerCase()),
        row(p ? 'Approvals' : 'Approvals needed', approvals),
        row(p ? 'Decide before' : '', p && p.state === 'PROPOSED' && expires && `${time(expires)} (${timeZone()})`),
        row('Reasons', reasons.map((r) => clean(r)).join(', ')),
        row('Why, says the assistant', said(text.rationale || agentText(args.rationale), 2048)),
        row('Note from the approver', said(text.note, 2048)),
        row('Digest', el('code', null, clean((p && p.digest) || answer.digest || '')))),
      saidNote(),
      failed && el('p', { class: 'error', role: 'alert' }, clean(failed, 500)),
      passed && !canSubmit && el('p', null, 'Ask the assistant to submit it for approval.'),
      p && !link && el('p', null, 'Open Approvals in the console to see it there.'),
      linkText && el('p', null, 'In the console: ', el('code', null, link)),
      el('p', { class: 'muted', role: 'status' }, busy),
      el('div', { class: 'row' },
        canSubmit && button('Submit for approval', submit, { class: 'primary', id: 'next', 'aria-disabled': String(!!busy) }),
        link && !linkText && button('Open in console', () => open(link), { class: 'primary', id: 'next', 'aria-disabled': String(!!busy) }),
        p && host.capabilities.serverTools && button('Check status', check, { id: 'check', 'aria-disabled': String(!!busy) }))]);
    if (focus && root.querySelector(focus)) root.querySelector(focus).focus();
  };
  return render();
});
