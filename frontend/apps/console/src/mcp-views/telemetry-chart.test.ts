// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { HOSTILE, answer, openView, said } from './host';

const at = (i: number) => new Date(Date.UTC(2026, 11, 24) + i * 3600000).toISOString();
const bucket = (i: number, name = 'temp', avg: number | null = 20 + i) => ({
  bucketStart: at(i),
  ...(avg === null ? { count: 0 } : { avg, min: avg - 1, max: avg + 1, count: 4 }),
  untrusted: { name: said(name) },
});
const trend = (buckets: object[], extra: object = {}) =>
  answer({ buckets, window: { deviceToken: 'd1', startTime: at(0), endTime: at(6), intervalSeconds: 3600 }, ...extra });
const open = (result: object, options = {}) => openView('telemetry-chart', result, {}, options);

describe('telemetry chart view', () => {
  it('leaves gaps open, says how many, and shows the unit and range', async () => {
    const view = await open(trend([bucket(0), bucket(1), bucket(3, 'temp', null), bucket(4), bucket(5)],
      { units: [{ untrusted: { name: said('temp'), unit: said('Cel', 'operator') } }] }));
    expect(view.document.querySelectorAll('path.line')).toHaveLength(2);
    expect(view.text()).toContain('2 of 6 intervals have no numeric reading');
    // The unit is today's; the readings may be older than it.
    expect(view.document.querySelector('h1')!.textContent).toBe('temp (unit now: Cel)');
    expect(view.document.querySelector('.readout')!.textContent).not.toContain('Cel');
    expect(view.text()).toContain('one point per hour');
    expect(view.text()).toContain('24 Dec 2026');
    expect(view.text()).toContain('UTC');
    await view.click('Show values');
    expect(view.document.querySelectorAll('tbody tr')).toHaveLength(5);
    expect(view.calls()).toEqual([]);
  });

  it('draws one metric at a time and switches', async () => {
    const view = await open(trend([bucket(0), bucket(1), bucket(0, 'volts', 230), bucket(1, 'volts', 231)], { unitsUnavailable: true }));
    expect(view.text()).toContain('unit could not be read');
    await view.click('volts');
    expect(view.document.querySelector('h1')!.textContent).toContain('volts');
    expect(view.text()).toContain('231');
  });

  it('shows hostile names and units as text', async () => {
    const view = await open(trend([bucket(0, HOSTILE), bucket(1, HOSTILE), bucket(1, 'b')],
      { units: [{ untrusted: { name: said(HOSTILE), unit: said(HOSTILE, 'operator') } }] }));
    expect(view.text()).toContain('<img src=x');
    expect(view.planted()).toBe(0);
  });

  it('would be caught building markup from what it was told', async () => {
    const view = await open(trend([bucket(0, HOSTILE), bucket(1, HOSTILE)]), {
      edit: (html: string) => {
        const edited = html.replace(/node\.append\(/, 'for (const c of children.flat(Infinity)) if (typeof c === "string") node.insertAdjacentHTML("beforeend", c); node.append(');
        expect(edited).not.toBe(html);
        return edited;
      },
    });
    expect(view.planted()).toBeGreaterThan(0);
  });

  it('says so when there is nothing, too much, or nothing numeric', async () => {
    const none = await open(trend([]));
    expect(none.text()).toContain('No numeric readings');
    expect(none.text()).not.toMatch(/device has no/);
    expect((await open(trend(Array.from({ length: 1001 }, (_, i) => bucket(i))))).text()).toContain('too many');
    expect((await open(trend([bucket(0, 'mode', null)]))).text()).toContain('numeric');
  });

  it('draws values and ranges of any size without stalling', { timeout: 20000 }, async () => {
    const flat = await open(trend([bucket(0, 'n', 2 ** 60), { ...bucket(1, 'n'), avg: 2 ** 60 + 512, min: 2 ** 60 + 512, max: 2 ** 60 + 512 }]));
    expect(flat.document.querySelectorAll('.grid').length).toBeLessThan(10);
    const wide = answer({ buckets: [{ ...bucket(0), bucketStart: '0001-01-01T00:00:00Z' }, bucket(1)],
      window: { deviceToken: 'd1', startTime: '0001-01-01T00:00:00Z', endTime: '9999-12-31T00:00:00Z', intervalSeconds: 3600 } });
    expect((await open(wide)).document.querySelectorAll('svg text').length).toBeLessThan(20);
    const apart = await open(trend([bucket(0, 'n', -1.7e308), bucket(1, 'n', 1.7e308)]));
    expect(apart.text()).toContain('cannot be drawn');
  });

  it('shows a refusal as text, and ignores a message that is not from the host', async () => {
    const view = await open({ isError: true, content: [{ type: 'text', text: `exceeds 1000 rows ${HOSTILE}` }] });
    expect(view.text()).toContain('exceeds 1000 rows <img');
    await view.deliver({ method: 'ui/notifications/tool-result', params: trend([bucket(0)]) }, null);
    expect(view.text()).toContain('exceeds 1000 rows');
    expect(view.planted()).toBe(0);
  });

  it('reads the text when a host passes on nothing else', async () => {
    const { content } = trend([bucket(0), bucket(1)]);
    const view = await open({ content });
    expect(view.document.querySelectorAll('path.line')).toHaveLength(1);
  });
});
