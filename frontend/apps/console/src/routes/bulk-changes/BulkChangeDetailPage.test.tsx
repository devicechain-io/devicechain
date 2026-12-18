// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { BulkChange } from '@/lib/api/bulk-changes';
import type { BulkChangeLinesQuery } from '@/gql/device-management/graphql';

const { header, readContract, lines, gql } = vi.hoisted(() => ({
  header: vi.fn(), readContract: vi.fn(), lines: vi.fn(), gql: vi.fn(),
}));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(),
  gql,
}));

import BulkChangeDetailPage from './BulkChangeDetailPage';

const change: BulkChange = {
  token: 'rollout',
  name: 'Meter configuration',
  kind: 'config.set',
  dispatch: 'DISPATCHED',
  evidence: 'OPEN',
  createdAt: '2026-12-15T12:00:00Z',
  initiator: 'operator',
  targetKind: 'SNAPSHOT',
  targetCount: 300,
  executor: 'IDLE',
  pauseReason: null,
  holdCode: null,
  holdSince: null,
  lastProgressAt: null,
  lastErrorCode: null,
  contractVersion: 3,
  contractDigest: 'sha256:sealed',
  progress: {
    planned: 0,
    posted: 300,
    refused: 0,
    skipped: 0,
    cancelled: 0,
    awaitingEvidence: 31,
    confirmed: 269,
    serverApplied: 0,
    failed: 0,
    superseded: 0,
    ambiguous: 0,
    resolved: 0,
  },
};

const line: BulkChangeLinesQuery['bulkChangeLines']['results'][number] = {
  ordinal: 27,
  targetToken: 'meter-27',
  redacted: false,
  posting: 'POSTED',
  settlement: 'CONFIRMED',
  code: null,
  detail: null,
  lastErrorCode: null,
};

function visit() {
  render(
    <MemoryRouter initialEntries={['/bulk-changes/rollout']}>
      <Routes><Route path="/bulk-changes/:token" element={<BulkChangeDetailPage />} /></Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  header.mockReset().mockResolvedValue({ bulkChange: change });
  readContract.mockReset().mockResolvedValue({
    bulkChange: { contractDigest: change.contractDigest, contract: '{"waveSizes":[100,200]}' },
  });
  lines.mockReset().mockResolvedValue({
    bulkChangeLines: { results: [], pagination: { pageEnd: 0, totalRecords: 0 } },
  });
  gql.mockReset().mockImplementation((area, document, variables) => {
    if (area !== 'device-management') throw new Error('Unexpected GraphQL area');
    const query = String(document);
    if (query.includes('query BulkChangeContract')) return readContract(variables);
    if (query.includes('bulkChange(token: $token)')) return header(variables);
    if (query.includes('bulkChangeLines(token: $token, criteria: $criteria)')) return lines(variables);
    throw new Error('Unexpected GraphQL document');
  });
});
afterEach(cleanup);

const dispatchLabels = {
  DRAFT: 'Draft',
  PLANNING: 'Planning',
  READY: 'Ready',
  RUNNING: 'Running',
  PAUSED: 'Paused',
  DISPATCHED: 'Dispatched',
  ABORTED: 'Aborted',
} satisfies Record<BulkChange['dispatch'], string>;

describe('Bulk change detail', () => {
  it.each(Object.entries(dispatchLabels))('renders %s independently of open evidence', async (dispatch, label) => {
    header.mockResolvedValueOnce({ bulkChange: { ...change, dispatch } });
    visit();

    expect(await screen.findByText(`Dispatch · ${label}`)).toBeTruthy();
    expect(screen.getByText('Evidence · Open')).toBeTruthy();
    expect(screen.getByText('Idle')).toBeTruthy();
    expect(header).toHaveBeenCalledWith({ token: 'rollout' });
    expect(await screen.findByText('There are no change lines on this page.')).toBeTruthy();
  });

  it('renders executor health and the server hold or pause reason', async () => {
    header.mockResolvedValueOnce({
      bulkChange: { ...change, dispatch: 'RUNNING', executor: 'HELD', holdCode: 'WAITING_FOR_WAVE' },
    }).mockResolvedValueOnce({
      bulkChange: { ...change, dispatch: 'PAUSED', executor: 'IDLE', pauseReason: 'FAILURE_THRESHOLD' },
    });
    visit();

    expect(await screen.findByText('Waiting on a hold')).toBeTruthy();
    expect(screen.getByText('WAITING_FOR_WAVE')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
    expect(await screen.findByText('FAILURE_THRESHOLD')).toBeTruthy();
    expect(screen.queryByText('WAITING_FOR_WAVE')).toBeNull();
  });

  it('shows the contract, operation totals and only planned counts per wave', async () => {
    visit();

    expect(await screen.findByRole('heading', { name: change.name })).toBeTruthy();
    expect(screen.getByText('sha256:sealed')).toBeTruthy();
    fireEvent.click(await screen.findByText('View contract JSON'));
    expect(screen.getByText(/"waveSizes"/)).toBeTruthy();
    const totals = screen.getByRole('heading', { name: 'Operation-wide counts' }).closest('section')!;
    expect(within(totals).getByText('Awaiting evidence').nextElementSibling?.textContent).toBe('31');
    expect(within(totals).getByText('Confirmed').nextElementSibling?.textContent).toBe('269');

    const waves = screen.getByRole('heading', { name: 'Wave plan' }).closest('section')!;
    expect(within(waves).getByText('Planned targets per wave')).toBeTruthy();
    expect(within(waves).getByText('Wave 1').nextElementSibling?.textContent).toBe('100');
    expect(within(waves).getByText('Wave 2').nextElementSibling?.textContent).toBe('200');
    expect(within(waves).getByText('Live counts per wave are not available.')).toBeTruthy();
  });

  it.each(['{}', '{"waveSizes":[100,"200"]}'])('shows unavailable waves when the contract is %s', async (contract) => {
    readContract.mockResolvedValueOnce({ bulkChange: { contractDigest: change.contractDigest, contract } });
    visit();

    expect(await screen.findByText('No planned wave sizes are available for this change.')).toBeTruthy();
    expect(screen.getByText('Live counts per wave are not available.')).toBeTruthy();
    expect(screen.queryByText('Wave 1')).toBeNull();
  });

  it('shows planning progress without requesting an unsealed contract', async () => {
    header.mockResolvedValueOnce({
      bulkChange: { ...change, dispatch: 'PLANNING', contractDigest: '' },
    });
    visit();

    expect(await screen.findByText('Dispatch · Planning')).toBeTruthy();
    expect(screen.getByText('The contract is unavailable.')).toBeTruthy();
    expect(screen.getByText('Live counts per wave are not available.')).toBeTruthy();
    expect(readContract).not.toHaveBeenCalled();
    expect(String(gql.mock.calls[0][1])).not.toMatch(/^\s*contract\s*$/m);
  });

  it('discards a contract fetched after its digest changed', async () => {
    readContract.mockResolvedValueOnce({
      bulkChange: { contractDigest: 'sha256:changed', contract: '{"waveSizes":[100,200]}' },
    });
    visit();

    expect(await screen.findByText('The contract is unavailable.')).toBeTruthy();
    expect(screen.queryByText('Wave 1')).toBeNull();
  });

  it('pages from the last ordinal and keeps posting, settlement, errors, and redaction visible', async () => {
    const first = {
      bulkChangeLines: {
        results: [{ ...line, redacted: true, code: 'TARGET_REDACTED', detail: 'Identifiers erased' }],
        pagination: { pageEnd: 1, totalRecords: 2 },
      },
    };
    const next = {
      bulkChangeLines: {
        results: [{ ...line, ordinal: 35, targetToken: 'meter-35', settlement: null, lastErrorCode: 'RETRYABLE' }],
        pagination: { pageEnd: 1, totalRecords: 1 },
      },
    };
    lines.mockResolvedValueOnce(first).mockResolvedValueOnce(next).mockResolvedValueOnce(first);
    visit();

    const row = (await screen.findByText('Redacted')).closest('tr')!;
    expect(within(row).queryByText('meter-27')).toBeNull();
    expect(within(row).getByText('Posted')).toBeTruthy();
    expect(within(row).getByText('Confirmed')).toBeTruthy();
    expect(within(row).getByText('TARGET_REDACTED')).toBeTruthy();
    expect(within(row).getByText('Identifiers erased')).toBeTruthy();
    expect(lines).toHaveBeenLastCalledWith({ token: 'rollout', criteria: { pageNumber: 1, pageSize: 20 } });
    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    expect(await screen.findByText('meter-35')).toBeTruthy();
    expect(lines).toHaveBeenLastCalledWith({
      token: 'rollout', criteria: { pageNumber: 1, pageSize: 20, afterOrdinal: 27 },
    });
    expect(screen.getByText('No verdict')).toBeTruthy();
    expect(screen.getByText('Last retryable error · RETRYABLE')).toBeTruthy();
    expect((screen.getByRole('button', { name: 'Next' }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole('button', { name: 'Prev' }));
    expect(await screen.findByText('Redacted')).toBeTruthy();
    expect(lines).toHaveBeenLastCalledWith({ token: 'rollout', criteria: { pageNumber: 1, pageSize: 20 } });
    expect(header).toHaveBeenCalledTimes(1);
  });

  it('distinguishes a load failure from a missing change and does not request its lines', async () => {
    header.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ bulkChange: null });
    visit();

    expect((await screen.findByRole('alert')).textContent).toContain('This bulk change could not be loaded.');
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByText('This bulk change was not found.')).toBeTruthy();
    expect(lines).not.toHaveBeenCalled();
  });

  it('keeps the header visible when the lines fail and retries only the lines', async () => {
    lines.mockRejectedValueOnce(new Error('offline'));
    visit();

    expect((await screen.findByRole('alert')).textContent).toContain('Change lines could not be loaded.');
    expect(screen.getByRole('heading', { name: change.name })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(lines).toHaveBeenCalledTimes(2));
    expect(header).toHaveBeenCalledTimes(1);
  });
});
