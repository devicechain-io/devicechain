// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import { Pagination } from './pagination';

afterEach(cleanup);

it('shows the reported range when the total and next-page flag are unknown', () => {
  render(<Pagination pageNumber={1} pageSize={10} pagination={{ pageStart: 1, pageEnd: 3, totalRecords: null }}
    onPageChange={() => {}} />);
  expect(screen.getByText('Showing 1–3')).toBeTruthy();
  expect(screen.queryByText('No results')).toBeNull();
});

it('shows no results for a known empty page and disables Next', () => {
  render(<Pagination pageNumber={1} pageSize={10} pagination={{ pageStart: 0, pageEnd: 0, totalRecords: 0 }}
    onPageChange={() => {}} />);
  expect(screen.getByText('No results')).toBeTruthy();
  expect((screen.getByRole('button', { name: 'Next' }) as HTMLButtonElement).disabled).toBe(true);
});
