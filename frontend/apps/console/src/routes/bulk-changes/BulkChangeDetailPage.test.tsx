// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import type { BulkChange } from '@/lib/api/bulk-changes';
import { formatDateTime } from '@/lib/format';
import type { BulkChangeLinesQuery } from '@/gql/bulk-changes/graphql';

const { header, readContract, lines, gql } = vi.hoisted(() => ({
  header: vi.fn(), readContract: vi.fn(), lines: vi.fn(), gql: vi.fn(),
}));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { typ: 'access', authorities: ['device:read'] } }),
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
  createdAt: '2026-12-15T12:00:00Z', expiresAt: null,
  initiator: 'operator',
  targetKind: 'SNAPSHOT',
  targetCount: 300,
  executor: 'IDLE',
  pauseReason: null,
  holdCode: null,
  holdSince: null,
  lastProgressAt: null,
  lastErrorCode: null,
  lastErrorAt: null,
  reversalOf: null,
  safety: { effectivePostsPerSecond: 10, effectiveFailureThreshold: null, effectiveAmbiguityThreshold: null },
  contractVersion: 3,
  contractDigest: 'sha256:sealed',
  progress: {
    planned: 0,
    retrying: 0,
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
  lastErrorAt: null,
};

const lastErrorAt = '2026-12-15T12:01:02Z';
const earlierErrorAt = '2026-12-15T11:14:00Z';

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

  it('shows a finished change and its applied line with a recovered error', async () => {
    header.mockResolvedValueOnce({ bulkChange: { ...change, lastErrorCode: 'DEADLOCK', lastErrorAt } });
    lines.mockResolvedValueOnce({
      bulkChangeLines: { results: [{ ...line, lastErrorCode: 'DEADLOCK', lastErrorAt: earlierErrorAt }],
        pagination: { pageEnd: 1, totalRecords: 1 } },
    });
    visit();

    expect(await screen.findByRole('heading', { level: 1, name: 'Meter configuration' })).toBeTruthy();
    expect(screen.queryByText('Preview')).toBeNull();
    const diagnostic = (await screen.findByText('Last error')).nextElementSibling as HTMLElement;
    expect(diagnostic.textContent).toContain('DEADLOCK');
    expect(within(diagnostic).getByText(formatDateTime(lastErrorAt)).getAttribute('datetime')).toBe(lastErrorAt);
    const row = (await screen.findByText('Recovered error · DEADLOCK')).closest('tr')!;
    expect(within(row).getByText(formatDateTime(earlierErrorAt)).getAttribute('datetime')).toBe(earlierErrorAt);
    expect(screen.queryByText(/current retry error/i)).toBeNull();
  });

  it('keeps the latest historical error separate from a different line still retrying', async () => {
    header.mockResolvedValueOnce({
      bulkChange: { ...change, dispatch: 'RUNNING', lastErrorCode: 'LOCK_TIMEOUT', lastErrorAt,
        progress: { ...change.progress, planned: 1, posted: 1, retrying: 1 } },
    });
    lines.mockResolvedValueOnce({
      bulkChangeLines: { results: [{ ...line, lastErrorCode: 'LOCK_TIMEOUT' }], pagination: { pageEnd: 1, totalRecords: 2 } },
    }).mockResolvedValueOnce({
      bulkChangeLines: { results: [{ ...line, ordinal: 28, posting: 'PLANNED', settlement: null,
        lastErrorCode: 'DEVICE_BUSY', lastErrorAt: earlierErrorAt }],
        pagination: { pageEnd: 1, totalRecords: 1 } },
    });
    visit();

    const diagnostic = (await screen.findByText('Last error')).nextElementSibling as HTMLElement;
    expect(diagnostic.textContent).toContain('LOCK_TIMEOUT');
    expect(within(diagnostic).getByText(formatDateTime(lastErrorAt)).getAttribute('datetime')).toBe(lastErrorAt);
    expect(screen.getByText('Retrying').nextElementSibling?.textContent).toBe('1');
    expect(await screen.findByText('Recovered error · LOCK_TIMEOUT')).toBeTruthy();
    expect(screen.queryByText(/current retry error/i)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    const row = (await screen.findByText('Current retry error · DEVICE_BUSY')).closest('tr')!;
    expect(within(row).getByText(formatDateTime(earlierErrorAt)).getAttribute('datetime')).toBe(earlierErrorAt);
  });

  it.each(['REFUSED', 'SKIPPED', 'CANCELLED', 'DISPATCHING', 'POSTING_UNKNOWN'] as const)(
    'shows the recorded retry error and its time for a %s line',
    async (posting) => {
      lines.mockResolvedValueOnce({
        bulkChangeLines: { results: [{ ...line, posting, settlement: null, lastErrorCode: 'DEVICE_BUSY', lastErrorAt }],
          pagination: { pageEnd: 1, totalRecords: 1 } },
      });
      visit();

      const row = (await screen.findByText('Last retryable error · DEVICE_BUSY')).closest('tr')!;
      expect(within(row).getByText(formatDateTime(lastErrorAt)).getAttribute('datetime')).toBe(lastErrorAt);
      expect(within(row).queryByText(/current retry error|recovered error/i)).toBeNull();
    },
  );

  it('shows no retry diagnostic before the first error', async () => {
    lines.mockResolvedValueOnce({
      bulkChangeLines: { results: [{ ...line, posting: 'PLANNED', settlement: null }],
        pagination: { pageEnd: 1, totalRecords: 1 } },
    });
    visit();

    const row = (await screen.findByText('meter-27')).closest('tr')!;
    expect(within(row).getByText('—')).toBeTruthy();
    expect(within(row).queryByText(/last error|current retry error|recovered error|last retryable error/i)).toBeNull();
  });

  it('shows RATE_LIMIT in a neutral pacing badge', async () => {
    header.mockResolvedValueOnce({
      bulkChange: { ...change, dispatch: 'RUNNING', executor: 'HELD', holdCode: 'RATE_LIMIT', holdSince: lastErrorAt },
    });
    visit();

    const badge = await screen.findByText('Pacing');
    expect(badge.classList.contains('text-muted-foreground')).toBe(true);
    expect(screen.getByText('Waiting for posting permits to become available for this change, its tenant, and the instance.')).toBeTruthy();
    expect(screen.getByText('Pacing since').nextElementSibling?.textContent).toBe(formatDateTime(lastErrorAt));
    expect(screen.queryByText('RATE_LIMIT')).toBeNull();
    expect(screen.queryByText('Waiting on a hold')).toBeNull();
  });

  it('shows an unknown hold code verbatim and keeps an unclassified error with its time', async () => {
    header.mockResolvedValueOnce({
      bulkChange: { ...change, dispatch: 'RUNNING', executor: 'HELD', holdCode: 'FUTURE_HOLD',
        lastErrorCode: 'FUTURE_RETRY', lastErrorAt, progress: { ...change.progress, planned: 1, retrying: null } },
    });
    lines.mockResolvedValueOnce({
      bulkChangeLines: { results: [{ ...line, posting: 'POSTING_UNKNOWN', lastErrorCode: 'FUTURE_RETRY' }],
        pagination: { pageEnd: 1, totalRecords: 1 } },
    });
    visit();

    expect(await screen.findByText('FUTURE_HOLD')).toBeTruthy();
    expect(screen.getByText('Waiting on a hold')).toBeTruthy();
    expect(screen.queryByText(/pacing/i)).toBeNull();
    const diagnostic = screen.getByText('Last error').nextElementSibling as HTMLElement;
    expect(screen.queryByText('Retrying')).toBeNull();
    expect(diagnostic.textContent).toContain('FUTURE_RETRY');
    expect(within(diagnostic).getByText(formatDateTime(lastErrorAt)).getAttribute('datetime')).toBe(lastErrorAt);
    expect(await screen.findByText('Last retryable error · FUTURE_RETRY')).toBeTruthy();
    expect(screen.queryByText(/current retry error|recovered error/i)).toBeNull();
  });

  it('falls back to the old detail query on a field refusal and retries the new query on refresh', async () => {
    const message = 'Cannot query field "lastErrorAt" on type "BulkChange".';
    header.mockRejectedValueOnce(new GraphQLRequestError(message, 200, [{ message }])).mockResolvedValueOnce({
      bulkChange: { ...change, dispatch: 'RUNNING', lastErrorCode: 'DEADLOCK', progress: { ...change.progress, planned: 1 } },
    }).mockResolvedValueOnce({ bulkChange: { ...change, lastErrorCode: 'DEADLOCK', lastErrorAt } });
    visit();

    expect(await screen.findByText('Last error')).toBeTruthy();
    const documents = gql.mock.calls.map(([, document]) => String(document));
    const fallback = documents.find((document) => document.includes('query BulkChangeWithoutRetryDiagnostics'));
    expect(fallback).toBeDefined();
    expect(fallback).not.toMatch(/lastErrorAt|retrying/);
    expect(screen.queryByText('Retrying')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
    expect(await screen.findByText(formatDateTime(lastErrorAt))).toBeTruthy();
  });

  it('keeps line diagnostics and pagination when an older responder lacks the line error time', async () => {
    const message = 'Cannot query field "lastErrorAt" on type "BulkChangeLine".';
    const { lastErrorAt: _missing, ...legacyLine } = line;
    const pagination = { pageEnd: 1, totalRecords: 2 };
    lines.mockRejectedValueOnce(new GraphQLRequestError(message, 200, [{ message }])).mockResolvedValueOnce({
      bulkChangeLines: { results: [{ ...legacyLine, lastErrorCode: 'DEADLOCK' }], pagination },
    }).mockResolvedValueOnce({
      bulkChangeLines: { results: [{ ...line, ordinal: 28, lastErrorCode: 'DEVICE_BUSY', lastErrorAt }],
        pagination: { pageEnd: 1, totalRecords: 1 } },
    });
    visit();

    const row = (await screen.findByText('Recovered error · DEADLOCK')).closest('tr')!;
    expect(row.querySelector('time')).toBeNull();
    const lineDocuments = () => gql.mock.calls.map(([, document]) => String(document))
      .filter((document) => document.includes('query BulkChangeLines'));
    expect(lineDocuments()[0]).toMatch(/lastErrorAt/);
    expect(lineDocuments()[1]).toContain('query BulkChangeLinesWithoutErrorTime');
    expect(lineDocuments()[1]).not.toMatch(/lastErrorAt/);
    expect(lines.mock.calls[0]).toEqual(lines.mock.calls[1]);

    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    const nextRow = (await screen.findByText('Recovered error · DEVICE_BUSY')).closest('tr')!;
    expect(within(nextRow).getByText(formatDateTime(lastErrorAt)).getAttribute('datetime')).toBe(lastErrorAt);
    expect(lineDocuments()[2]).toMatch(/lastErrorAt/);
    expect(lines).toHaveBeenLastCalledWith({
      token: 'rollout', criteria: { pageNumber: 1, pageSize: 20, afterOrdinal: 27 },
    });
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
    expect(screen.getByText('Recovered error · RETRYABLE')).toBeTruthy();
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
