// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import '@/i18n/config';
import { EmptyState } from './empty-state';
import { PendingPage } from './pending-page';

afterEach(cleanup);

const show = (query: { loading: boolean; error: string | null; refetch: () => void }) => render(
  <MemoryRouter initialEntries={['/updates/artifacts/fw%2F1']}>
    <Routes><Route path="/updates/artifacts/:token" element={<PendingPage id="fw/1" query={query} />} /></Routes>
  </MemoryRouter>,
);

it('offers Retry after a failed read, and only then', () => {
  const refetch = vi.fn();
  show({ loading: false, error: 'boom', refetch });
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  expect(refetch).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole('link')).toBeNull();
});

it('leads back to the list when the record is not there, without calling it an error', () => {
  show({ loading: false, error: null, refetch: vi.fn() });
  expect(screen.getByText(/“fw\/1” was found/)).toBeTruthy();
  expect(screen.queryByRole('alert')).toBeNull();
  expect(screen.getByRole('link', { name: 'Back to the list' }).getAttribute('href')).toBe('/updates/artifacts');
});

it('an empty list offers to clear its filters while one is set, else to create', () => {
  const clear = vi.fn();
  const create = { label: 'New role', onClick: vi.fn() };
  const { rerender } = render(<EmptyState description="No roles." create={create} onClearFilters={clear} />);
  expect(screen.queryByText('No roles.')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
  expect(clear).toHaveBeenCalledTimes(1);
  rerender(<EmptyState description="No roles." create={create} />);
  fireEvent.click(screen.getByRole('button', { name: 'New role' }));
  expect(create.onClick).toHaveBeenCalledTimes(1);
});
