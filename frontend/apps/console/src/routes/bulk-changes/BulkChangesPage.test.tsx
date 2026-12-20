// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { BulkChangesQuery } from '@/gql/device-management/graphql';

const gql = vi.hoisted(() => vi.fn());
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { typ: 'access', authorities: ['device:read'] } }),
}));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(),
  gql,
}));

import BulkChangesPage from './BulkChangesPage';

const newest: BulkChangesQuery['bulkChanges']['results'][number] = {
  token: 'newest',
  name: 'Newest change',
  kind: 'config.set',
  dispatch: 'DISPATCHED',
  evidence: 'OPEN',
  createdAt: '2026-12-15T12:00:00Z',
  targetCount: 40,
};
const older = { ...newest, token: 'older', name: 'Older change', createdAt: '2026-12-14T12:00:00Z' };

function visit() {
  render(
    <MemoryRouter initialEntries={['/bulk-changes']}>
      <Routes><Route path="/bulk-changes" element={<BulkChangesPage />} /></Routes>
    </MemoryRouter>,
  );
}

function chooseFilter(filter: string, option: string) {
  fireEvent.keyDown(screen.getByRole('combobox', { name: filter }), { key: 'Enter' });
  fireEvent.click(screen.getByRole('option', { name: option }));
}

function expectCriteria(criteria: Record<string, unknown>) {
  expect(gql).toHaveBeenLastCalledWith('device-management', expect.anything(), { criteria });
  const doc = String(gql.mock.lastCall?.[1]);
  expect(doc).toContain('bulkChanges(criteria: $criteria)');
  expect(doc).not.toContain('progress');
}

beforeEach(() => gql.mockReset());
afterEach(cleanup);

describe('Bulk changes list', () => {
  it('uses server order, links to detail, and pages both ways', async () => {
    const first = { results: [newest, older], pagination: { pageStart: 1, pageEnd: 20, totalRecords: 21 } };
    const last = {
      results: [{ ...older, token: 'last', name: 'Last change' }],
      pagination: { pageStart: 21, pageEnd: 21, totalRecords: 21 },
    };
    gql.mockResolvedValueOnce({ bulkChanges: first })
      .mockResolvedValueOnce({ bulkChanges: last })
      .mockResolvedValueOnce({ bulkChanges: first });
    visit();

    await screen.findByRole('link', { name: 'Newest change' });
    expect(screen.getByRole('heading', { level: 1, name: 'Bulk changes' })).toBeTruthy();
    expect(screen.queryByText('Preview')).toBeNull();
    expect(screen.getAllByRole('link').map((link) => link.textContent)).toEqual(['Newest change', 'Older change']);
    expect(screen.getByRole('link', { name: 'Newest change' }).getAttribute('href')).toBe('/bulk-changes/newest');
    expectCriteria({ pageNumber: 1, pageSize: 20 });
    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    expect(await screen.findByRole('link', { name: 'Last change' })).toBeTruthy();
    expectCriteria({ pageNumber: 2, pageSize: 20 });
    expect((screen.getByRole('button', { name: 'Next' }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole('button', { name: 'Prev' }));
    expect(await screen.findByRole('link', { name: 'Newest change' })).toBeTruthy();
    expectCriteria({ pageNumber: 1, pageSize: 20 });
  });

  it('resets to page one and sends all selected filters together', async () => {
    gql.mockResolvedValueOnce({
      bulkChanges: { results: [newest], pagination: { pageStart: 1, pageEnd: 20, totalRecords: 21 } },
    }).mockResolvedValueOnce({
      bulkChanges: { results: [older], pagination: { pageStart: 21, pageEnd: 21, totalRecords: 21 } },
    }).mockResolvedValue({
      bulkChanges: { results: [], pagination: { pageStart: 1, pageEnd: 0, totalRecords: 0 } },
    });
    visit();
    fireEvent.click(await screen.findByRole('button', { name: 'Next' }));
    await screen.findByRole('link', { name: 'Older change' });

    chooseFilter('Dispatch status', 'Dispatched');
    expect(await screen.findByText('No bulk changes match these filters.')).toBeTruthy();
    expectCriteria({ pageNumber: 1, pageSize: 20, dispatch: 'DISPATCHED' });
    chooseFilter('Evidence status', 'Open');
    await waitFor(() => expectCriteria({ pageNumber: 1, pageSize: 20, dispatch: 'DISPATCHED', evidence: 'OPEN' }));
    chooseFilter('Change type', 'Set configuration');
    await waitFor(() => expectCriteria({
      pageNumber: 1, pageSize: 20, dispatch: 'DISPATCHED', evidence: 'OPEN', kind: 'config.set',
    }));
  });

  it.each([
    ['Set facet', 'facets.set'],
    ['Enable or disable devices', 'devices.setEnabled'],
    ['Change group membership', 'groups.membership'],
  ])('marks %s as Preview before selection and sends its kind unchanged', async (label, kind) => {
    gql.mockResolvedValue({
      bulkChanges: { results: [], pagination: { pageStart: 1, pageEnd: 0, totalRecords: 0 } },
    });
    visit();

    chooseFilter('Change type', `${label} Preview`);
    await waitFor(() => expectCriteria({ pageNumber: 1, pageSize: 20, kind }));
  });

  it('shows a retryable error distinct from an empty list', async () => {
    gql.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({
      bulkChanges: { results: [], pagination: { pageStart: 1, pageEnd: 0, totalRecords: 0 } },
    });
    visit();
    expect((await screen.findByRole('alert')).textContent).toContain('Bulk changes could not be loaded.');
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByText('There are no bulk changes yet.')).toBeTruthy();
  });
});
