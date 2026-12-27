// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The card of one get_device_status result.
const FIRST = 5; // readings before "Show all"

// Only ASSERTED is a statement about the connection. Everything else is silence or its absence.
const presence = (data) => {
  const s = data.state;
  if (data.unavailable.includes('state')) return ['unknown', 'Unknown', 'The connection state could not be read.'];
  if (!s) return ['unknown', 'Never reported', 'No data has arrived from this device yet.'];
  if (s.presenceSource === 'ASSERTED') {
    return s.active ? ['good', 'Connected', s.lastConnectTime && `Since ${time(s.lastConnectTime)}.`]
      : ['bad', 'Disconnected', s.lastDisconnectTime && `Since ${time(s.lastDisconnectTime)}.`];
  }
  const within = s.inactivityTimeout > 0 ? ` within ${duration(s.inactivityTimeout)}` : ' recently';
  // Judged by the two times on the card: the flag follows them later.
  const quiet = (Date.parse(data.readAt) - Date.parse(s.lastActivityTime)) / 1000;
  const reporting = s.inactivityTimeout > 0 && !Number.isNaN(quiet) ? quiet <= s.inactivityTimeout : s.active;
  return reporting ? ['good inferred', 'Reporting', `Inferred: data arrived${within}.`]
    : ['warn inferred', 'Not reporting', `Inferred: no data arrived${within}. The device may still be connected.`];
};

const reading = (m, textUnavailable) => {
  const text = m.untrusted && m.untrusted.text;
  if (text) return said(text, 60);
  if (typeof m.value !== 'number') return m.dataType === 'STRING' && textUnavailable ? 'text not available' : 'no value';
  if (m.dataType === 'BOOLEAN') return m.value ? 'true' : 'false';
  return [number(m.value), m.untrusted && m.untrusted.unit ? [' ', said(m.untrusted.unit, 24)] : ''];
};

start((first) => {
  let data = first;
  let all = false;
  let busy = false;
  let failed = '';

  const measurements = () => {
    if (data.unavailable.includes('measurements')) return el('p', { class: 'error' }, 'The readings could not be read.');
    if (!data.measurements.length) return el('p', { class: 'muted' }, 'No readings yet.');
    return [el('table', null,
      el('thead', null, el('tr', null, ['Metric', 'Value', 'Time'].map((h) => el('th', { scope: 'col' }, h)))),
      el('tbody', null, data.measurements.slice(0, all ? undefined : FIRST).map((m) => el('tr', null,
        el('td', null, said(m.untrusted && m.untrusted.name, 60) || 'Unnamed metric'), el('td', null, reading(m, data.textUnavailable)),
        el('td', { class: 'when' }, m.occurredTime ? time(m.occurredTime, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' }) : '–'))))),
    all && data.measurementsTotal > data.measurements.length
      && el('p', { class: 'muted' }, `${data.measurements.length} of ${data.measurementsTotal} readings.`)];
  };

  const alarms = () => {
    if (data.unavailable.includes('alarms')) return el('p', { class: 'error' }, 'The alarms could not be read.');
    if (!data.openAlarms.length) return el('p', { class: 'muted' }, 'No open alarms.');
    return [el('ul', null, data.openAlarms.map((a) => el('li', null,
      el('strong', { class: a.severity === 'CRITICAL' || a.severity === 'MAJOR' ? 'bad' : 'warn' }, clean(a.severity)), ' ',
      said(a.untrusted && a.untrusted.alarmKey, 80) || clean(a.token),
      el('span', { class: 'muted' }, `${a.raisedTime ? ` · since ${time(a.raisedTime)}` : ''}${a.acknowledged ? ' · acknowledged' : ''}${a.suppression ? ' · on maintenance hold' : ''}`)))),
    data.openAlarmsTotal > data.openAlarms.length && el('p', { class: 'muted' }, `${data.openAlarms.length} of ${data.openAlarmsTotal} open alarms.`),
    data.suppressionUnavailable && el('p', { class: 'muted' }, 'Maintenance holds could not be checked.')];
  };

  const render = (focus) => {
    const d = data.device;
    const [look, word, why] = presence(data);
    const name = said(d.untrusted && d.untrusted.name);
    root.replaceChildren();
    fill(root, null, [
      heading(name || clean(d.token)),
      el('p', { class: 'muted' }, [name && `Device ${clean(d.token)}`, d.deviceType && `Type ${clean(d.deviceType)}`].filter(Boolean).join(' · ')),
      el('p', null, el('span', { class: `badge ${look}` }, word)), why && el('p', { class: 'muted' }, why),
      data.state && data.state.lastActivityTime && el('p', { class: 'muted' }, `Last data: ${time(data.state.lastActivityTime)}`),
      el('h2', null, 'Open alarms'), alarms(),
      el('h2', null, 'Latest readings'), measurements(),
      saidNote(),
      el('p', { class: 'muted', role: 'status' }, busy ? 'Reading…' : `Read ${time(data.readAt)} (${timeZone()})`),
      failed && el('p', { class: 'error', role: 'alert' }, `Not refreshed; this is the earlier answer. ${clean(failed, 500)}`),
      el('div', { class: 'row' },
        host.capabilities.serverTools && button('Refresh', refresh, { id: 'refresh', ...(busy ? { 'aria-disabled': 'true' } : {}) }),
        data.measurements.length > FIRST && button(all ? 'Show fewer' : `Show all ${data.measurements.length} readings`,
          () => { all = !all; render('#all'); }, { id: 'all', 'aria-expanded': String(all) }))]);
    if (focus && root.querySelector(focus)) root.querySelector(focus).focus();
  };

  async function refresh() {
    if (busy) return;
    [busy, failed] = [true, ''];
    render('#refresh');
    try {
      const fresh = resultData(await callTool('get_device_status', { deviceToken: data.device.token }));
      if (!fresh || !fresh.device) throw new Error('The answer cannot be shown here.');
      data = fresh;
    } catch (error) { failed = error.message; }
    busy = false;
    render('#refresh');
  }

  if (!data.device || !Array.isArray(data.unavailable)) return say('This view does not know this answer. Read the text instead.', 'error');
  return render();
});
