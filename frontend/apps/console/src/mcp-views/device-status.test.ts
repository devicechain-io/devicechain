// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { HOSTILE, answer, openView, said } from './host';

const T = '2026-12-24T10:00:00Z';
const EARLIER = '2026-12-24T09:49:59Z';
const metric = (name: string, more: object = { value: 4.2, dataType: 'DOUBLE' }, text: object = {}) =>
  ({ occurredTime: T, ...more, untrusted: { name: said(name), ...text } });
const state = (active: boolean, presenceSource: string) =>
  ({ deviceToken: 'd1', active, presenceSource, inactivityTimeout: 600, lastConnectTime: T, lastDisconnectTime: T, lastActivityTime: active ? T : EARLIER });
const status = (over: object = {}) => answer({
  device: { token: 'd1', deviceType: 'freezer', untrusted: { name: said('Freezer') } }, readAt: T, state: state(true, 'ASSERTED'),
  measurements: [metric('temp')], measurementsTotal: 1, openAlarms: [], openAlarmsTotal: 0, unavailable: [], ...over,
});
const open = (result: object, options = {}) => openView('device-status', result, {}, options);
const badge = (view: Awaited<ReturnType<typeof open>>) => view.document.querySelector('.badge')!.textContent;

describe('device status view', () => {
  it('says offline only when the transport said so', async () => {
    expect(badge(await open(status()))).toBe('Connected');
    expect(badge(await open(status({ state: state(false, 'ASSERTED') })))).toBe('Disconnected');
    for (const source of ['INFERRED', '', 'asserted']) {
      const view = await open(status({ state: state(false, source) }));
      expect(badge(view)).toBe('Not reporting');
      expect(view.text()).toContain('within 10 minutes. The device may still be connected.');
      expect(badge(await open(status({ state: state(true, source) })))).toBe('Reporting');
    }
    expect(badge(await open(status({ state: undefined })))).toBe('Never reported');
  });

  it.each([[1, '1 second'], [60, '1 minute'], [3600, '1 hour'], [86400, '1 day'], [90, '90 seconds'], [7200, '2 hours']])(
    'says a timeout of %i seconds as "within %s"', async (inactivityTimeout, words) => {
      const view = await open(status({ state: { ...state(false, 'INFERRED'), lastActivityTime: '2020-01-01T00:00:00Z', inactivityTimeout } }));
      expect(view.text()).toContain(`no data arrived within ${words}.`);
    });

  it('judges an inferred state by the times it shows, not by a flag that can lag', async () => {
    const stale = await open(status({ state: { ...state(true, 'INFERRED'), lastActivityTime: EARLIER } }));
    expect(badge(stale)).toBe('Not reporting');
    expect(stale.text()).toContain('no data arrived within 10 minutes');
    expect(badge(await open(status({ state: { ...state(false, 'INFERRED'), lastActivityTime: T } })))).toBe('Reporting');
    expect(badge(await open(status({ state: { ...state(false, 'INFERRED'), lastActivityTime: undefined } })))).toBe('Not reporting');
  });

  it('says when an alarm is on hold, and when holds are unknown', async () => {
    const alarm = { token: 'a1', severity: 'MAJOR', untrusted: { alarmKey: said('door', 'operator') } };
    const held = await open(status({ openAlarms: [{ ...alarm, suppression: { windowToken: 'w', until: T } }], openAlarmsTotal: 1 }));
    expect(held.text()).toContain('on maintenance hold');
    expect(held.text()).not.toContain('could not be checked');
    expect((await open(status({ openAlarms: [alarm], openAlarmsTotal: 1, suppressionUnavailable: true }))).text()).toContain('Maintenance holds could not be checked.');
  });

  it('names a part that could not be read instead of showing it empty', async () => {
    const view = await open(status({ state: undefined, measurements: [], unavailable: ['state', 'measurements', 'alarms'] }));
    expect(badge(view)).toBe('Unknown');
    expect(view.text()).toContain('The alarms could not be read.');
    expect(view.text()).toContain('The readings could not be read.');
    expect(view.text()).not.toMatch(/No open alarms|No readings/);
  });

  it('shows hostile names, values, units and keys as text', async () => {
    const view = await open(status({
      device: { token: 'd1', untrusted: { name: said(HOSTILE) } },
      measurements: [metric(HOSTILE, { dataType: 'STRING' }, { text: said(HOSTILE) }), metric('b', { value: 1 }, { unit: said(HOSTILE, 'operator') })],
      openAlarms: [{ token: 'a1', severity: 'MAJOR', untrusted: { alarmKey: said(HOSTILE, 'operator') } }], openAlarmsTotal: 1,
    }));
    expect(view.text().split('<img src=x').length).toBe(6);
    expect(view.planted()).toBe(0);
  });

  it('shows five readings first, then all it was given, and how many there are', async () => {
    const measurements = Array.from({ length: 50 }, (_, i) => metric(`m${i}`));
    const view = await open(status({ measurements, measurementsTotal: 60 }));
    expect(view.document.querySelectorAll('tbody tr')).toHaveLength(5);
    await view.click('Show all 50 readings');
    expect(view.document.querySelectorAll('tbody tr')).toHaveLength(50);
    expect(view.text()).toContain('50 of 60 readings.');
  });

  it('shows a boolean as a word, and unknown text as unknown', async () => {
    const view = await open(status({ textUnavailable: true, measurements: [metric('door', { value: 0, dataType: 'BOOLEAN' }), metric('mode', { dataType: 'STRING' })] }));
    expect([...view.document.querySelectorAll('tbody td:nth-child(2)')].map((c) => c.textContent)).toEqual(['false', 'text not available']);
  });

  it('refreshes on request only, once at a time, and keeps the old answer when refused', async () => {
    const view = await open(status());
    expect(view.calls()).toEqual([]);
    await view.click('Refresh');
    await view.click('Refresh');
    expect(view.calls()).toEqual([{ name: 'get_device_status', arguments: { deviceToken: 'd1' } }]);
    await view.answerCalls();
    expect(view.text()).toContain('Not refreshed; this is the earlier answer. refused');
    expect(badge(view)).toBe('Connected');

    const fresh = await open(status(), { answers: { get_device_status: status({ state: state(false, 'ASSERTED') }) } });
    await fresh.click('Refresh');
    await fresh.answerCalls();
    expect(badge(fresh)).toBe('Disconnected');
  });

  it('has no Refresh where the assistant cannot call tools for it', async () => {
    expect((await open(status(), { capabilities: {} })).buttons()).toEqual([]);
  });
});
