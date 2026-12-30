// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The card of one proposal: a dry run, a stored proposal, or get_proposal's answer. It draws
// only what the server answered, and Submit sends exactly the arguments it shows, which carry
// the digest of the check. It cannot approve or reject; the server has no such tool, and people
// decide in the console.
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
const KIND_OF = {
  propose_alarm_action: (args) => ({ ack: 'ALARM_ACK', clear: 'ALARM_CLEAR' })[args.action],
  propose_command: () => 'COMMAND_SEND', propose_bulk_change: () => 'BULK_CHANGE', propose_intent: () => 'INTENT_PUBLISH',
};
// The arguments this card has a name for, in the order it shows them.
const LABELS = {
  name: 'Name', deviceToken: 'Device', alarmTokens: 'Alarms', deviceTokens: 'Devices', payload: 'Values', spec: 'Intent', expiresAt: 'Deliver before',
  rationale: 'Why, says the assistant', expectedDigest: 'Digest', requestId: 'Request key',
};
const LAST = ['rationale', 'expectedDigest', 'requestId'];
const PLAIN = ['deviceToken', 'expectedDigest', 'requestId'];

const row = (name, ...value) => (value.flat(Infinity).some((v) => v || v === 0) ? [el('dt', null, name), el('dd', null, ...value)] : null);
// Spaces at the ends of a text are part of it, and are given a ground so that they can be seen.
const spaced = (text) => {
  const from = text.length - text.trimStart().length;
  const to = Math.max(from, text.trimEnd().length);
  const edge = (part) => part && el('span', { class: 'edge' }, part);
  return [edge(text.slice(0, from)), text.slice(from, to), edge(text.slice(to))];
};
// whole shows all of a text. A long one scrolls, and says so with its length.
const whole = (value, label, look = 'said') => {
  if (value === undefined || value === null) return '';
  const text = clean(typeof value === 'string' ? value : JSON.stringify(value, null, 2), Infinity) || '(empty)';
  const long = text.length > 200 || text.split('\n').length > 8;
  if (!long && !text.includes('\n')) return el('bdi', { class: `whole ${look}` }, spaced(text));
  return [el('pre', { tabindex: '0', role: 'group', 'aria-label': label }, el('bdi', { class: look }, spaced(text))),
    long && el('p', { class: 'muted' }, `${text.length} characters. Scroll to read all of it.`)];
};
const wholeRow = (label, value, look) => row(label, whole(value, label, look));
const tokens = (label, list, count) => {
  const name = count === 1 ? label.replace(/s$/, '') : `${label} (${count})`;
  return list.length > SHOWN_TARGETS ? wholeRow(name, list.join('\n'), 'plain') : row(name, list.map((t) => clean(t, Infinity)).join(', '));
};
const deliverBefore = (value) => row(LABELS.expiresAt, value && `${time(value, { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit' })} (${timeZone()})`);

// sentRows shows every argument that Submit would send, also one this card does not know.
const sentRows = (args, kind, last) => {
  const at = (key) => (Object.hasOwn(LABELS, key) ? Object.keys(LABELS).indexOf(key) : 99);
  const keys = Object.keys(args).filter((k) => LAST.includes(k) === last).sort((a, b) => at(a) - at(b));
  return keys.map((key) => {
    const value = args[key];
    if ((key === 'action' && kind) || key === 'dryRun') return null; // the title, and what Submit means
    if ((key === 'alarmTokens' || key === 'deviceTokens') && Array.isArray(value)) return tokens(LABELS[key], value, value.length);
    if (key === 'expiresAt') return deliverBefore(value);
    const label = key === 'name' && kind === 'COMMAND_SEND' ? 'Command' : Object.hasOwn(LABELS, key) ? LABELS[key] : clean(key);
    return wholeRow(label, value, PLAIN.includes(key) ? 'plain' : undefined);
  });
};

// offered is what a passed check offers to send, or null.
const offered = (answer) => {
  try {
    const args = JSON.parse(answer.submit.untrusted.arguments.value);
    return SUBMITS.includes(answer.submit.tool) && args && typeof args === 'object' ? args : null;
  } catch { return null; }
};
// The offer must be bound to the check on screen. One that is not could store something else.
const CHANGED = 'this changed since it was checked; run the check again';
const bound = (answer, args) => !!args && typeof args.expectedDigest === 'string' && args.expectedDigest !== '' && args.expectedDigest === answer.digest;
// Without an offer, the server's preview still says what was checked.
const previewed = ({ preview }) => {
  if (Array.isArray(preview)) return preview.length ? { alarmTokens: preview.map((a) => a.alarmToken) } : {};
  const text = (preview && preview.untrusted) || {};
  const value = (marked) => (marked ? marked.value : undefined);
  return preview && text.command ? { deviceToken: preview.deviceToken || value(text.deviceToken), name: value(text.command), payload: value(text.payload), expiresAt: preview.cutoff } : {};
};

// member is the exact text of one member of a JSON object, or ''. The text is cut out, not parsed
// and written again: that would round a long number.
const member = (json, key) => {
  const parts = [...json.matchAll(/"(?:\\.|[^"\\])*"|[{}[\],:]|[^\s{}[\],:]+/g)];
  for (let i = 0, depth = 0, from = -1; i < parts.length; i++) {
    const [part] = parts[i];
    if (part === '{' || part === '[') depth++;
    if (part === '}' || part === ']') depth--;
    if (from >= 0 && depth === 1) return json.slice(from, parts[i].index + part.length);
    if (from < 0 && depth === 1 && part[0] === '"' && parts[i + 1] && parts[i + 1][0] === ':' && JSON.parse(part) === key) from = parts[++i + 1].index;
  }
  return '';
};
// A stored command is kept as a record of what was asked and what was checked. The values the device
// gets are one part of it. A record this view does not know is shown whole.
const sentValues = (marked) => {
  try {
    const { intent } = JSON.parse(marked.value);
    if (intent.payloadPresent === false) return null;
    const value = intent.payloadPresent === true && member(member(marked.value, 'intent'), 'payload');
    return value ? { value } : marked;
  } catch { return marked; }
};

// The only address a card opens is the console the server itself named in this document. A link
// in the answer came through the host, which could have replaced it.
const safeLink = (value) => {
  try {
    const url = new URL(value);
    return root.dataset.console && url.origin === root.dataset.console && !url.username && !url.password
      && url.pathname.startsWith('/approvals/') ? url.href : '';
  } catch { return ''; }
};

start((first) => {
  let answer = first.token && first.state ? { proposal: first } : first;
  let offer = offered(answer);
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
    const sent = resultData(await callTool(answer.submit.tool, offer));
    if (!sent || !sent.status) throw new Error('The answer cannot be shown here. Ask the assistant for the proposal.');
    answer = sent;
    offer = offered(sent);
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
    const passed = !p && answer.status === 'DRY_RUN' && answer.verdict === 'APPROVE';
    const changed = passed && offer && !bound(answer, offer);
    const canSubmit = passed && offer && !changed && host.capabilities.serverTools;
    const args = offer || previewed(answer);
    const kind = p ? p.kind : offer ? KIND_OF[answer.submit.tool](offer) : args.name ? 'COMMAND_SEND' : '';
    const [look, word, why] = p ? STATES[p.state] || ['unknown', clean(p.state), '']
      : passed ? ['unknown inferred', 'Not sent', 'Checked only. Nobody can see it until you submit it.']
        : ['bad', 'Not allowed', 'The platform would not accept this proposal. Nothing was stored.'];
    const reasons = (p ? p.reasons : answer.reasons) || [];
    const preview = answer.preview || {};
    const hiding = Array.isArray(preview) ? preview.filter((a) => a.hidesLiveCondition).length : 0;
    const plan = answer.plan;
    const approvals = p ? `${p.approvals.length} of ${p.requiredApprovals}` : answer.requiredApprovals ? String(answer.requiredApprovals) : '';
    const expires = p ? p.expiresAt : answer.expiresAt;
    const link = p && p.reviewUrl ? safeLink(p.reviewUrl) : '';
    const linkText = link && (showLink || !host.capabilities.openLinks);
    root.replaceChildren();
    fill(root, null, [
      heading(KINDS[kind] || `Proposal ${clean(kind || '')}`),
      el('p', null, el('span', { class: `badge ${look}` }, word)), why && el('p', { class: 'muted' }, why),
      hiding > 0 && el('p', { class: 'warn' }, `The condition is still active on ${hiding} of these alarms. Clearing hides it.`),
      el('dl', null,
        p ? [['Name', text.name], ['Device', !p.deviceToken && text.deviceToken], ['Command', text.command], ['Values', p.kind === 'COMMAND_SEND' ? sentValues(text.payload) : text.payload], ['Change', text.change], ['Intent', text.spec]]
          .map(([label, marked]) => marked && wholeRow(label, marked.value))
          : sentRows(args, kind, false),
        p && tokens('Targets', p.targets, p.targetCount || p.targets.length),
        p && text.otherTargets && wholeRow('Other targets', text.otherTargets.map((t) => t.value).join('\n')),
        p && deliverBefore(p.commandCutoff),
        plan && row('Plan', `${plan.admittedCount} can be changed, ${plan.refusedCount} cannot`,
          plan.refusals.length > 0 && `: ${plan.refusals.map((r) => `${clean(r.token, 128)} ${clean(r.code)}`).join(', ')}`),
        typeof preview.memberCount === 'number' && row('Devices in the group', String(preview.memberCount)),
        row('Impact', clean((p && p.impact) || preview.impact || '').toLowerCase() || (passed && 'Worked out on submission')),
        row(p ? 'Approvals' : 'Approvals needed', approvals),
        row(p ? 'Decide before' : '', p && p.state === 'PROPOSED' && expires && `${time(expires)} (${timeZone()})`),
        row('Reasons', reasons.map((r) => clean(r)).join(', ')),
        text.rationale && wholeRow(LABELS.rationale, text.rationale.value),
        text.note && wholeRow('Note from the approver', text.note.value),
        !p && sentRows(args, kind, true),
        !offer && wholeRow(LABELS.expectedDigest, (p && p.digest) || answer.digest, 'plain')),
      saidNote(),
      failed && el('p', { class: 'error', role: 'alert' }, clean(failed, 500)),
      changed && el('p', { class: 'error', role: 'alert' }, CHANGED),
      passed && !canSubmit && !changed && el('p', null, 'Ask the assistant to submit it for approval.'),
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
