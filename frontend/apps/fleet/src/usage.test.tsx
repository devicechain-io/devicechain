// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { routes } from './App';
import i18n from 'i18next';
import './i18n/config';
import { MemorySession } from './provider';
import { axisTop } from './usage-chart';
import { addUp, recentMonths } from './usage';
import type { InstanceUsage, UsageMonth } from './contract.generated';
import en from './i18n/locales/en/fleet.json';

const totals = (events: number | null, missingDays: number): InstanceUsage['totals'] => ({
  eventsIngested: { total: events, sealedDays: 3 - missingDays, missingDays },
  registeredDeviceDays: { total: 30, sealedDays: 3, missingDays: 0 },
  commandsAccepted: { total: null, sealedDays: 0, missingDays: 3 },
});
const month: UsageMonth = {
  month: '2026-12', closedDays: 3, notAvailable: ['aiCalls', 'connectorDispatches', 'logicalBytes'],
  instances: [
    { clusterId: 'east', instanceName: 'acme', problem: '', collectedAt: '2026-12-04T01:00:00Z', ageSeconds: 300, totals: totals(1500, 1), unreportedDays: [] },
    { clusterId: 'west', instanceName: 'beta', problem: 'unreachable', collectedAt: '2026-12-01T01:00:00Z', ageSeconds: 259_200, totals: totals(null, 3), unreportedDays: [] },
  ],
  days: [
    { day: '2026-12-01', eventsIngested: 1500, registeredDevices: 10, commandsAccepted: null, missing: ['eventsIngested', 'commandsAccepted'] },
    { day: '2026-12-02', eventsIngested: null, registeredDevices: 10, commandsAccepted: null, missing: ['eventsIngested', 'commandsAccepted'] },
    { day: '2026-12-03', eventsIngested: 0, registeredDevices: 10, commandsAccepted: null, missing: ['commandsAccepted'] },
  ],
};

function open(path: string, ...responses: unknown[]) {
  const send = vi.fn<typeof fetch>(async () => {
    const value = responses.shift();
    return value instanceof Response ? value : Response.json(value);
  });
  vi.stubGlobal('fetch', send);
  render(<RouterProvider router={createMemoryRouter(routes(new MemorySession('test-provider-identity')), { initialEntries: [path] })} />);
  return send;
}

beforeEach(() => i18n.changeLanguage('en'));
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it('shows missing days as missing, never as zero', async () => {
  const send = open('/projects/alpha/usage?month=2026-12', month);
  await screen.findByRole('heading', { name: en.usage.title });
  expect(send.mock.calls[0]![0]).toBe('/provider/v1/projects/alpha/usage?month=2026-12');
  const chart = screen.getByRole('group', { name: en.usage.eventsIngested });
  expect([...chart.querySelectorAll('[data-state]')].map(bar => bar.getAttribute('data-state'))).toEqual(['partial', 'missing', 'complete']);
  fireEvent.keyDown(chart, { key: 'ArrowRight' });
  fireEvent.keyDown(chart, { key: 'ArrowRight' });
  expect(within(chart).getByText(en.usage.unknown)).toBeTruthy();

  const beta = screen.getByRole('link', { name: 'beta' }).closest('tr')!;
  expect(within(beta).getAllByText(en.usage.unknown)).toHaveLength(2);
  expect(within(beta).getByText(en.usage.problem.unreachable)).toBeTruthy();
  expect(within(beta).getByText('3 days ago')).toBeTruthy();
  expect(screen.getByText(/AI calls, connector dispatches, stored bytes/)).toBeTruthy();

  fireEvent.click(screen.getByRole('button', { name: en.usage.asTable }));
  const row = screen.getByText('Dec 2').closest('tr')!;
  expect(within(row).getByText(en.usage.unknown)).toBeTruthy();
  expect(within(screen.getByText('Dec 3').closest('tr')!).getByText('0')).toBeTruthy();
});

it('does not call a day without tenants missing', async () => {
  const quiet = { day: '2026-12-01', eventsIngested: null, registeredDevices: null, commandsAccepted: null, missing: [] };
  open('/projects/alpha/usage?month=2026-12', { ...month, days: [quiet, ...month.days.slice(1)] });
  const chart = await screen.findByRole('group', { name: en.usage.eventsIngested });
  expect([...chart.querySelectorAll('[data-state]')].map(bar => bar.getAttribute('data-state'))).toEqual(['empty', 'missing', 'complete']);
  expect(screen.getByText(en.usage.state.empty)).toBeTruthy();
});

it('downloads the CSV with the session header and reports a cut file', async () => {
  const send = open('/projects/alpha/usage?month=2026-12', month, new Response('month\n'), new Response(new ReadableStream({
    start: controller => controller.error(new TypeError('connection cut')),
  })));
  const saved = vi.fn(() => 'blob:usage');
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: saved, revokeObjectURL: vi.fn() }));
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
  fireEvent.click(await screen.findByRole('button', { name: en.usage.csvDay }));
  await waitFor(() => expect(saved).toHaveBeenCalledOnce());
  expect(send.mock.calls[1]![0]).toBe('/provider/v1/projects/alpha/usage/export?month=2026-12&rows=day');
  await waitFor(() => expect(screen.getByRole<HTMLButtonElement>('button', { name: en.usage.csvMonth }).disabled).toBe(false));
  fireEvent.click(screen.getByRole('button', { name: en.usage.csvMonth }));
  await screen.findByRole('alert');
  expect(saved).toHaveBeenCalledOnce();
});

it('walks from an instance to a tenant and shows its corrections', async () => {
  const send = open('/projects/alpha/usage/instance?month=2026-12&cluster=east&instance=acme',
    { items: [{ tenant: 'a', epoch: '', totals: totals(12, 0), corrections: 1 }], nextAfter: 'a~' },
    {
      days: [
        { day: '2026-12-01', state: 'reported', eventsIngested: 12, registeredDevices: 1, commandsAccepted: null },
        { day: '2026-12-02', state: 'absent', eventsIngested: null, registeredDevices: null, commandsAccepted: null },
      ],
      corrections: [{ day: '2026-12-01', figure: 'eventsIngested', oldValue: 10, newValue: 12, recordedAt: '2026-12-03T00:00:00Z' }],
    });
  expect((await screen.findByRole('link', { name: en.next })).getAttribute('href')).toContain('after=a%7E');
  fireEvent.click(screen.getByRole('link', { name: 'a' }));
  await screen.findByRole('heading', { name: 'a' });
  expect(send.mock.calls[1]![0]).toBe('/provider/v1/projects/alpha/usage/tenant?month=2026-12&cluster=east&instance=acme&tenant=a');
  const states = [...document.querySelectorAll('[data-state]')].map(bar => bar.getAttribute('data-state'));
  expect(states).toEqual(['complete', 'absent']);
  const correction = within(screen.getByText(en.usage.before).closest('table')!).getAllByRole('cell').map(cell => cell.textContent);
  expect(correction.slice(0, 4)).toEqual(['Dec 1', en.usage.eventsIngested, '10', '12']);
  expect(screen.getByRole('link', { name: en.usage.back }).getAttribute('href')).toBe(
    '/projects/alpha/usage/instance?month=2026-12&figure=eventsIngested&cluster=east&instance=acme');
});

it('names the missing permission', async () => {
  open('/projects/alpha/usage', Response.json({ code: 'NotFound' }, { status: 404 }));
  expect((await screen.findByRole('alert')).textContent).toBe(en.usage.noAccess);
});

it('adds up and scales', () => {
  expect(addUp(month.instances, 'eventsIngested')).toEqual({ total: 1500, sealedDays: 2, missingDays: 4 });
  expect(addUp(month.instances, 'commandsAccepted').total).toBeNull();
  expect([0, 1, 7, 10, 11, 480].map(axisTop)).toEqual([1, 1, 10, 10, 20, 500]);
  expect(recentMonths('2026-12', '2024-01').slice(-2)).toEqual(['2025-12', '2024-01']);
  expect(recentMonths('2026-01', '2026-01')).toHaveLength(13);
});
