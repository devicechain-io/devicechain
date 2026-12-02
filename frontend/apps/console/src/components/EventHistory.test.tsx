// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The searchable event history: what it asks the server for as filters and pages change, and
// that it keeps every page reachable. The server applies a scoped member's scope; this view
// must send the same search and show exactly the rows that come back.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => gqlMock(...args),
}));

import { EventHistory } from './EventHistory';

type Criteria = Record<string, unknown> & { pageNumber: number };

// A page of `count` events, numbered from the page's first position. `tag` marks which
// search produced it, so a test can tell a stale page from a fresh one.
function page(pageNumber: number, count: number, hasMore: boolean, tag = 'e') {
  const start = (pageNumber - 1) * 25 + 1;
  return {
    events: {
      results: Array.from({ length: count }, (_, i) => ({
        id: `${tag}-${start + i}`,
        deviceToken: 'dev-1',
        eventType: 2,
        occurredTime: '2026-12-01T10:00:00Z',
        source: `${tag}-src-${start + i}`,
      })),
      pagination: { pageStart: start, pageEnd: start + count - 1, hasMore, totalRecords: null },
    },
  };
}

function criteriaCalls(): Criteria[] {
  return gqlMock.mock.calls.map((call) => (call[2] as { criteria: Criteria }).criteria);
}
const lastCriteria = () => criteriaCalls()[criteriaCalls().length - 1];

function renderHistory(props: Parameters<typeof EventHistory>[0] = { deviceToken: 'dev-1' }) {
  return render(
    <MemoryRouter>
      <EventHistory {...props} />
    </MemoryRouter>,
  );
}

const next = () => screen.getByRole('button', { name: /Next/ }) as HTMLButtonElement;
const prev = () => screen.getByRole('button', { name: /Prev/ }) as HTMLButtonElement;

afterEach(cleanup);
beforeEach(() => {
  gqlMock.mockReset();
});

describe('EventHistory paging', () => {
  it('pages past the first ten events, count-free, until the server says there are no more', async () => {
    gqlMock.mockImplementation((_s: string, _d: unknown, v: { criteria: Criteria }) =>
      Promise.resolve(v.criteria.pageNumber === 1 ? page(1, 25, true) : page(2, 3, false)),
    );
    renderHistory();
    expect(await screen.findByText('e-src-25')).toBeTruthy();
    expect(screen.getAllByRole('row')).toHaveLength(26);
    // Count-free: no exact total is asked for, and none is needed to offer Next.
    expect(lastCriteria()).toMatchObject({ deviceToken: 'dev-1', pageNumber: 1, pageSize: 25, includeTotal: false });
    expect(screen.getByText('Showing 1–25')).toBeTruthy();
    expect(prev().disabled).toBe(true);
    expect(next().disabled).toBe(false);

    fireEvent.click(next());
    expect(await screen.findByText('e-src-28')).toBeTruthy();
    expect(lastCriteria()).toMatchObject({ pageNumber: 2, includeTotal: false });
    expect(screen.getByText('Showing 26–28')).toBeTruthy();
    expect(next().disabled).toBe(true);
    expect(prev().disabled).toBe(false);
  });

  it('keeps an empty later page navigable back to the events', async () => {
    gqlMock.mockImplementation((_s: string, _d: unknown, v: { criteria: Criteria }) =>
      Promise.resolve(v.criteria.pageNumber === 1 ? page(1, 25, true) : page(2, 0, false)),
    );
    renderHistory();
    fireEvent.click(await screen.findByRole('button', { name: /Next/ }));
    expect(await screen.findByText(/No events on this page/)).toBeTruthy();
    // Not the "no events at all" state: the history exists, this page of it is empty.
    expect(screen.queryByText('No events received from this device yet.')).toBeNull();
    expect(prev().disabled).toBe(false);
    expect(next().disabled).toBe(true);
    fireEvent.click(prev());
    expect(await screen.findByText('e-src-1')).toBeTruthy();
    expect(lastCriteria().pageNumber).toBe(1);
  });

  it('shows the device empty state when the device has no events at all', async () => {
    gqlMock.mockResolvedValue(page(1, 0, false));
    renderHistory();
    expect(await screen.findByText('No events received from this device yet.')).toBeTruthy();
  });
});

describe('EventHistory filters', () => {
  async function onPageTwo() {
    gqlMock.mockImplementation((_s: string, _d: unknown, v: { criteria: Criteria }) =>
      Promise.resolve(page(v.criteria.pageNumber, 25, true, JSON.stringify(v.criteria).length.toString())),
    );
    renderHistory();
    fireEvent.click(await screen.findByRole('button', { name: /Next/ }));
    await waitFor(() => expect(lastCriteria().pageNumber).toBe(2));
  }

  it('filters by event type and starts again at page 1', async () => {
    await onPageTwo();
    fireEvent.click(screen.getByRole('button', { name: 'Alert' }));
    await waitFor(() => expect(lastCriteria()).toMatchObject({ eventTypes: [3], pageNumber: 1 }));
    fireEvent.click(screen.getByRole('button', { name: 'Location' }));
    await waitFor(() => expect(lastCriteria()).toMatchObject({ eventTypes: [1, 3], pageNumber: 1 }));
    fireEvent.click(screen.getByRole('button', { name: 'All types' }));
    await waitFor(() => expect(lastCriteria().eventTypes).toBeUndefined());
  });

  it('filters by a relationship anchor once it names a token, and restarts at page 1 when it changes', async () => {
    await onPageTwo();
    const calls = criteriaCalls().length;
    fireEvent.click(screen.getByRole('radio', { name: 'Customer' }));
    // A type with no token yet is not a filter: no new search for it.
    expect(criteriaCalls().length).toBe(calls);
    fireEvent.change(screen.getByRole('textbox', { name: /Asset, area, customer or group token/ }), { target: { value: 'acme' } });
    await waitFor(() => expect(lastCriteria()).toMatchObject({ anchor: { type: 'customer', token: 'acme' }, pageNumber: 1 }));

    fireEvent.click(next());
    await waitFor(() => expect(lastCriteria()).toMatchObject({ anchor: { type: 'customer', token: 'acme' }, pageNumber: 2 }));
    fireEvent.click(screen.getByRole('radio', { name: 'Area' }));
    await waitFor(() => expect(lastCriteria()).toMatchObject({ anchor: { type: 'area', token: 'acme' }, pageNumber: 1 }));
    fireEvent.change(screen.getByRole('textbox', { name: /Asset, area, customer or group token/ }), { target: { value: 'north' } });
    await waitFor(() => expect(lastCriteria()).toMatchObject({ anchor: { type: 'area', token: 'north' }, pageNumber: 1 }));
    // Every request kept the device filter alongside the anchor.
    for (const c of criteriaCalls()) expect(c.deviceToken).toBe('dev-1');
  });

  it('sends the custom range bounds, inclusive of the closing minute', async () => {
    gqlMock.mockResolvedValue(page(1, 1, false));
    renderHistory();
    await screen.findByText('e-src-1');
    fireEvent.click(screen.getByRole('radio', { name: 'Custom' }));
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-11-30T09:15' } });
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-11-30T10:30' } });
    await waitFor(() =>
      expect(lastCriteria()).toMatchObject({
        startTime: new Date('2026-11-30T09:15').toISOString(),
        endTime: new Date(new Date('2026-11-30T10:30').getTime() + 59_999).toISOString(),
      }),
    );
  });

  it('refuses an inverted custom range without asking the server', async () => {
    gqlMock.mockResolvedValue(page(1, 1, false));
    renderHistory();
    await screen.findByText('e-src-1');
    fireEvent.click(screen.getByRole('radio', { name: 'Custom' }));
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-11-30T09:00' } });
    await waitFor(() => expect(lastCriteria().endTime).toBeDefined());
    const calls = criteriaCalls().length;
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-11-30T10:00' } });
    expect((await screen.findByRole('alert')).textContent).toMatch(/start first/);
    expect(criteriaCalls().length).toBe(calls);
    expect(screen.queryByText('e-src-1')).toBeNull();
  });

  it('bounds a preset range back from the moment it was chosen', async () => {
    gqlMock.mockResolvedValue(page(1, 1, false));
    renderHistory();
    await screen.findByText('e-src-1');
    const before = Date.now();
    fireEvent.click(screen.getByRole('radio', { name: 'Last hour' }));
    await waitFor(() => expect(lastCriteria().startTime).toBeDefined());
    const { startTime, endTime } = lastCriteria() as unknown as { startTime: string; endTime: string };
    expect(Date.parse(endTime) - Date.parse(startTime)).toBe(3_600_000);
    expect(Date.parse(endTime)).toBeGreaterThanOrEqual(before - 1);
  });
});

describe('EventHistory navigation', () => {
  it('does not carry a page or rows of one device over to the next', async () => {
    gqlMock.mockImplementation((_s: string, _d: unknown, v: { criteria: Criteria & { deviceToken: string } }) =>
      Promise.resolve(page(v.criteria.pageNumber, 25, true, v.criteria.deviceToken)),
    );
    const view = renderHistory({ deviceToken: 'dev-1' });
    fireEvent.click(await screen.findByRole('button', { name: /Next/ }));
    expect(await screen.findByText('dev-1-src-26')).toBeTruthy();

    view.rerender(
      <MemoryRouter>
        <EventHistory deviceToken="dev-2" />
      </MemoryRouter>,
    );
    // dev-1's rows are gone at once, not left on screen under dev-2.
    expect(screen.queryByText('dev-1-src-26')).toBeNull();
    expect(await screen.findByText('dev-2-src-1')).toBeTruthy();
    expect(lastCriteria()).toMatchObject({ deviceToken: 'dev-2', pageNumber: 1 });
  });
});

describe('EventHistory across the tenant', () => {
  it('asks for no device and links each row to its device', async () => {
    gqlMock.mockResolvedValue(page(1, 2, false));
    renderHistory({ showDevice: true });
    const links = await screen.findAllByRole('link', { name: 'dev-1' });
    expect(links[0].getAttribute('href')).toBe('/devices/dev-1?tab=events');
    expect(lastCriteria().deviceToken).toBeUndefined();
  });
});
