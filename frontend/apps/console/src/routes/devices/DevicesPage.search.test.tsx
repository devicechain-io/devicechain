// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The device list name search and device-type filter. Both are server-side criteria
// (nameContains, deviceType) that ride the URL; clearing drops them. Only the transport is faked.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';

const h = vi.hoisted(() => ({ gql: vi.fn(), authorities: ['*'] }));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { username: 'ann', authorities: h.authorities, scopeAnchors: [] } }),
}));
vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => h.gql(...args) };
});

import DevicesPage from './DevicesPage';

const TYPE = { id: 't1', token: 'pump', name: 'Pump', icon: null, backgroundColor: null, foregroundColor: null, borderColor: null };
const EID = '89049032123451234512345678901235';
const ICCID = '8947010000123456784';
const device = (token: string) => ({
  id: token, token, name: `Device ${token}`, description: null, externalId: null, metadata: null,
  createdAt: '2026-10-01T00:00:00Z', enabled: true, disabledAt: null, deviceType: TYPE,
});

let sent: { op: string; variables: any }[] = [];
let deviceRows: string[] = [];
beforeEach(() => {
  h.authorities = ['*'];
  sent = [];
  deviceRows = ['pump-1'];
  h.gql.mockImplementation((service: string, doc: unknown, variables: any) => {
    if (service === 'user-management/settings') return Promise.resolve({ tokenMasks: '{}' });
    const op = /(?:query|mutation)\s+(\w+)/.exec(String(doc))?.[1] ?? '';
    sent.push({ op, variables });
    switch (op) {
      case 'Devices':
        return Promise.resolve({
          devices: { results: deviceRows.map(device), pagination: { pageStart: 1, pageEnd: deviceRows.length, totalRecords: deviceRows.length } },
        });
      case 'DeviceTypes':
        return Promise.resolve({
          deviceTypes: { results: [TYPE], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } },
        });
      case 'DeviceTypeByToken':
        return Promise.resolve({ deviceTypesByToken: [TYPE] });
      default:
        return Promise.resolve({});
    }
  });
});
afterEach(cleanup);

const renderPage = (search = '') =>
  render(
    <MemoryRouter initialEntries={[`/devices${search}`]}>
      <DevicesPage />
    </MemoryRouter>,
  );
const searches = () => sent.filter((s) => s.op === 'Devices').map((s) => s.variables.criteria);
const last = () => searches()[searches().length - 1];

describe('device creation link', () => {
  it('opens the ordinary blank create form without writing', async () => {
    renderPage('?new=1');
    const form = await screen.findByRole('dialog', { name: 'New device' });
    expect(form.querySelector('input')?.value).toBe('');
    expect(h.gql.mock.calls.some(([, doc]) => /mutation\s/.test(String(doc)))).toBe(false);
  });

  it('does not open the form for a reader', async () => {
    h.authorities = ['device:read'];
    renderPage('?new=1');
    await screen.findByText('Device pump-1');
    expect(screen.queryByRole('dialog')).toBeNull();
  });
});

describe('device search and type filter', () => {
  it('sends the typed name as nameContains after a pause, not per keystroke', async () => {
    renderPage();
    await screen.findByText('Device pump-1');
    const before = searches().length;
    const box = screen.getByLabelText('Search');
    fireEvent.change(box, { target: { value: 'pu' } });
    // A pause shorter than the debounce: the first keystroke must not have searched yet.
    await new Promise((r) => setTimeout(r, 60));
    fireEvent.change(box, { target: { value: 'pump' } });
    expect(searches().length).toBe(before);
    await waitFor(() => expect(last()).toMatchObject({ nameContains: 'pump' }));
    expect(searches().length).toBe(before + 1);
    expect(searches().some((c) => c.nameContains === 'pu')).toBe(false);
  });

  it('keeps a type picked while a typed name is still waiting out its pause', async () => {
    renderPage();
    await screen.findByText('Device pump-1');
    fireEvent.change(screen.getByLabelText('Search'), { target: { value: 'pu' } });
    fireEvent.click(document.getElementById('dev-filter-type') as HTMLButtonElement);
    fireEvent.click(await screen.findByText('Pump', { selector: 'span.block' }));
    await waitFor(() => expect(last()).toMatchObject({ nameContains: 'pu', deviceType: 'pump' }));
  });

  it('says the filters matched nothing when only a name is set', async () => {
    deviceRows = [];
    renderPage('?q=zzz');
    expect(await screen.findByText('Nothing matches these filters.')).toBeTruthy();
  });

  it('reads the name and type from the URL', async () => {
    renderPage('?q=pump&type=pump');
    await screen.findByText('Device pump-1');
    expect(searches()[0]).toMatchObject({ nameContains: 'pump', deviceType: 'pump' });
    expect((screen.getByLabelText('Search') as HTMLInputElement).value).toBe('pump');
    await waitFor(() => expect(document.getElementById('dev-filter-type')?.textContent).toContain('Pump'));
  });

  it('filters by a device type picked from a server search', async () => {
    renderPage();
    await screen.findByText('Device pump-1');
    fireEvent.click(document.getElementById('dev-filter-type') as HTMLButtonElement);
    fireEvent.click(await screen.findByText('Pump', { selector: 'span.block' }));
    await waitFor(() => expect(last()).toMatchObject({ deviceType: 'pump' }));
    // The picker asked the server, not a list it holds.
    expect(sent.some((s) => s.op === 'DeviceTypes' && s.variables.criteria.pageSize === 25)).toBe(true);
  });

  it('narrows the type picker on the server by what is typed into it', async () => {
    renderPage();
    await screen.findByText('Device pump-1');
    fireEvent.click(document.getElementById('dev-filter-type') as HTMLButtonElement);
    await screen.findByText('Pump', { selector: 'span.block' });
    fireEvent.change(screen.getByPlaceholderText('Search…'), { target: { value: 'pu' } });
    await waitFor(() =>
      expect(sent.some((s) => s.op === 'DeviceTypes' && s.variables.criteria.nameContains === 'pu')).toBe(true),
    );
  });

  it('exports the filtered list, not the whole registry', async () => {
    URL.createObjectURL = vi.fn(() => 'blob:x');
    URL.revokeObjectURL = vi.fn();
    renderPage('?q=pump&type=pump');
    await screen.findByText('Device pump-1');
    const before = searches().length;
    fireEvent.click(screen.getByRole('button', { name: /export csv/i }));
    await waitFor(() => expect(searches().length).toBeGreaterThan(before));
    expect(last()).toMatchObject({ nameContains: 'pump', deviceType: 'pump' });
    expect(last().pageSize).toBeGreaterThan(20);
  });

  it('clears both filters', async () => {
    renderPage('?q=pump&type=pump');
    await screen.findByText('Device pump-1');
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
    await waitFor(() => expect(last()).toEqual({ pageNumber: 1, pageSize: 20, deviceType: null }));
    expect((screen.getByLabelText('Search') as HTMLInputElement).value).toBe('');
  });

  it('ignores a blank search', async () => {
    renderPage('?q=%20%20');
    await screen.findByText('Device pump-1');
    expect(searches()[0]).not.toHaveProperty('nameContains');
  });
});

describe('eSIM search and CSV export', () => {
  it('keeps the exact filters permission-gated and excludes identifiers from the CSV', async () => {
    h.authorities = ['device:read'];
    const reply = h.gql.getMockImplementation()!;
    h.gql.mockImplementation(async (service, doc, variables) => {
      const data = await reply(service, doc, variables);
      if (data.devices) {
        // Even an overbroad downstream response must not put inventory in the CSV.
        data.devices.results = data.devices.results.map((row: object) => ({ ...row, esim: { eid: EID, iccid: ICCID } }));
      }
      return data;
    });
    let downloaded: Blob | undefined;
    const createURL = URL.createObjectURL;
    const revokeURL = URL.revokeObjectURL;
    URL.createObjectURL = vi.fn((blob: Blob) => { downloaded = blob; return 'blob:devices'; });
    URL.revokeObjectURL = vi.fn();
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
    try {
      renderPage();
      await screen.findByText('Device pump-1');
      expect(screen.queryByLabelText('Exact EID')).toBeNull();
      expect(screen.queryByLabelText('Exact ICCID')).toBeNull();
      fireEvent.click(screen.getByRole('button', { name: 'More filters' }));
      fireEvent.change(screen.getByLabelText('Connectivity provider'), { target: { value: 'Example carrier' } });
      fireEvent.click(screen.getByRole('button', { name: 'Apply eSIM filters' }));
      await waitFor(() => expect(last()).toMatchObject({ esimProvider: 'Example carrier' }));
      await waitFor(() => expect(screen.getByRole('button', { name: 'Export CSV' })).toHaveProperty('disabled', false));
      fireEvent.click(screen.getByRole('button', { name: 'Export CSV' }));
      await waitFor(() => expect(click).toHaveBeenCalledTimes(1));
      const wireCriteria = JSON.parse(JSON.stringify(last()));
      expect(wireCriteria).toMatchObject({ esimProvider: 'Example carrier' });
      expect(wireCriteria).not.toHaveProperty('eid');
      expect(wireCriteria).not.toHaveProperty('iccid');
      const csv = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(String(reader.result));
        reader.onerror = () => reject(reader.error);
        reader.readAsText(downloaded!);
      });
      expect(csv).toContain('Device pump-1');
      expect(csv).not.toMatch(/\b(?:EID|ICCID)\b/i);
      expect(csv).not.toContain(EID);
      expect(csv).not.toContain(ICCID);
    } finally {
      click.mockRestore();
      URL.createObjectURL = createURL;
      URL.revokeObjectURL = revokeURL;
    }
  });

  it('clears an eSIM filter that matched nothing', async () => {
    const reply = h.gql.getMockImplementation()!;
    h.gql.mockImplementation(async (service, doc, variables) => {
      const data = await reply(service, doc, variables);
      if (data.devices && variables.criteria.esimProvider) data.devices.results = [];
      return data;
    });
    renderPage();
    await screen.findByText('Device pump-1');
    fireEvent.click(screen.getByRole('button', { name: 'More filters' }));
    fireEvent.change(screen.getByLabelText('Connectivity provider'), { target: { value: 'Nobody' } });
    fireEvent.click(screen.getByRole('button', { name: 'Apply eSIM filters' }));
    expect(await screen.findByText('Nothing matches these filters.')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'More filters 1' })).toBeTruthy();
    fireEvent.click(screen.getAllByRole('button', { name: 'Clear filters' })[1]);
    expect(await screen.findByText('Device pump-1')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'More filters' })).toBeTruthy();
  });

  it('refuses a filtered export when its request reaches a v1.18 replica', async () => {
    const reply = h.gql.getMockImplementation()!;
    h.gql.mockImplementation(async (service, doc, variables) => {
      const response = await reply(service, doc, variables);
      if (response.devices && variables.criteria.pageSize > 20 && variables.criteria.eid) {
        const message = `Variable "criteria" received invalid input: Field "eid" is not defined by type "DeviceSearchCriteria". Input: ${EID}`;
        throw new GraphQLRequestError(message, 200, [{ message }]);
      }
      return response;
    });
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
    try {
      renderPage();
      await screen.findByText('Device pump-1');
      fireEvent.click(screen.getByRole('button', { name: 'More filters' }));
      fireEvent.change(screen.getByLabelText('Exact EID'), { target: { value: EID } });
      fireEvent.click(screen.getByRole('button', { name: 'Apply eSIM filters' }));
      await waitFor(() => expect(last()).toMatchObject({ eid: EID }));
      await waitFor(() => expect(screen.getByRole('button', { name: 'Export CSV' })).toHaveProperty('disabled', false));
      const before = searches().length;
      fireEvent.click(screen.getByRole('button', { name: 'Export CSV' }));
      const notice = await screen.findByText(/Export failed:/);
      expect(notice.textContent).toContain('This server cannot filter by eSIM yet.');
      expect(notice.textContent).not.toContain(EID);
      expect(searches().slice(before)).toEqual([expect.objectContaining({ eid: EID })]);
      expect(click).not.toHaveBeenCalled();
    } finally {
      click.mockRestore();
    }
  });
});
