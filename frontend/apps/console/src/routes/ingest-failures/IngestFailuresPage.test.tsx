// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The ingest-failures view: the reason chips narrow the list, a reason this console has no wording
// for is shown with its number (never as a neighbour), the device filter is seeded from the link a
// device page offers, and nothing on the screen promises a retry.

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import i18n from '@/i18n/config';

const listFailedEvents = vi.fn();
const getFailedEventSummary = vi.fn();
const getReplayAvailable = vi.fn();
const replayFailedEvents = vi.fn();
const getReplay = vi.fn();
const listReplays = vi.fn();
vi.mock('@/lib/api/ingest-failures', () => ({
  getReplayAvailable: () => getReplayAvailable(),
  replayFailedEvents: (...a: unknown[]) => replayFailedEvents(...a),
  getReplay: (...a: unknown[]) => getReplay(...a),
  listReplays: (...a: unknown[]) => listReplays(...a),
  listFailedEvents: (...a: unknown[]) => listFailedEvents(...a),
  getFailedEventSummary: (...a: unknown[]) => getFailedEventSummary(...a),
}));

// The caller's claims, swapped per test: the page is for device:write, not the viewer baseline.
let authorities = ['device:write'];
let scopeAnchors: string[] = [];
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({
    claims: { tenant: 'acme', username: 'ann', roles: [], authorities, typ: 'access', scopeAnchors },
  }),
}));

import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import IngestFailuresPage from './IngestFailuresPage';

const row = (over: Record<string, unknown>) => ({
  id: 'a1',
  occurredTime: '2026-11-02T12:00:00Z',
  sourceArea: 'device-management',
  reason: 'DEVICE_NOT_FOUND',
  reasonCode: 3,
  deviceToken: 'ghost-1',
  eventType: 2,
  error: 'no such device',
  correlation: '',
  suppressed: 0,
  overflow: false,
  payloadStatus: 'AVAILABLE',
  ...over,
});

beforeEach(async () => {
  authorities = ['device:write'];
  scopeAnchors = [];
  listFailedEvents.mockReset().mockResolvedValue({
    results: [
      row({ id: 'a3', suppressed: 41, payloadStatus: 'EXPIRED' }),
      row({ id: 'a2', reason: 'UNKNOWN', reasonCode: 99, deviceToken: null, error: 'x', payloadStatus: 'NOT_RETAINED' }),
      row({ id: 'a1', overflow: true, deviceToken: null }),
    ],
    pagination: { pageStart: 1, pageEnd: 3, totalRecords: 3 },
  });
  getFailedEventSummary.mockReset().mockResolvedValue([
    { reason: 'DEVICE_NOT_FOUND', reasonCode: 3, records: 43, suppressed: 41, devices: [{ deviceToken: 'ghost-1', records: 42 }] },
  ]);
  getReplayAvailable.mockReset().mockResolvedValue(false);
  replayFailedEvents.mockReset();
  getReplay.mockReset();
  listReplays.mockReset().mockResolvedValue([]);
  await i18n.changeLanguage('en');
});
afterEach(cleanup);

const renderAt = (url: string) =>
  render(
    <MemoryRouter initialEntries={[url]}>
      <ConfirmProvider>
        <IngestFailuresPage />
      </ConfirmProvider>
    </MemoryRouter>,
  );

describe('IngestFailuresPage', () => {
  it('shows the rows, the folded-in count and an unknown reason with its number', async () => {
    renderAt('/ingest-failures');
    expect(await screen.findAllByText('no such device')).toBeTruthy();
    expect(screen.getByText('+41 more')).toBeTruthy();
    expect(screen.getByText('Reason code 99')).toBeTruthy();
    expect(screen.getByText('Further records for this reason')).toBeTruthy();
    // an expired original reads as expired, on the row that has one
    expect(screen.getAllByText(/no longer held/)).toHaveLength(1);
    // a record that never held one says so, in its own words
    expect(screen.getAllByText('The original was not kept.')).toHaveLength(1);
    // the chip carries the summary's count
    expect(await screen.findByText(/Unknown device · 43/)).toBeTruthy();
  });

  it('narrows by reason when a chip is pressed, and says what the reason means', async () => {
    renderAt('/ingest-failures');
    await screen.findAllByText('no such device');
    fireEvent.click(await screen.findByText(/Unknown device · 43/));
    await waitFor(() =>
      expect(listFailedEvents).toHaveBeenLastCalledWith(expect.objectContaining({ reason: 'DEVICE_NOT_FOUND' })),
    );
    expect(screen.getByText(/No device has the ID the sender named/)).toBeTruthy();
    expect(screen.getByText(/Most affected: ghost-1 \(42\)/)).toBeTruthy();
  });

  it('seeds the device filter from the link a device page offers', async () => {
    renderAt('/ingest-failures?device=ghost-1');
    await waitFor(() =>
      expect(listFailedEvents).toHaveBeenCalledWith(expect.objectContaining({ deviceToken: 'ghost-1' })),
    );
  });

  it('opens with the period a link names, and with a day when it names none it offers', async () => {
    const day = 24 * 3600_000;
    for (const [query, span] of [['?range=168', 7 * day], ['?range=5', day]] as const) {
      listFailedEvents.mockClear();
      renderAt(`/ingest-failures${query}`);
      await waitFor(() => expect(listFailedEvents).toHaveBeenCalled());
      expect(Math.abs(Date.now() - span - Date.parse(listFailedEvents.mock.calls[0][0].since))).toBeLessThan(60_000);
      cleanup();
    }
  });

  it('offers decoder failures as a reason and seeds the filter from the link the Decoder tab offers', async () => {
    renderAt('/ingest-failures?reason=DECODE_FAILED');
    await waitFor(() =>
      expect(listFailedEvents).toHaveBeenCalledWith(expect.objectContaining({ reason: 'DECODE_FAILED' })),
    );
    expect(screen.getByRole('button', { name: /Decoder failed/ }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.getByText(/payload decoder could not turn an uplink into readings/)).toBeTruthy();
  });

  it('ignores a reason in the link that it does not know', async () => {
    renderAt('/ingest-failures?reason=NOPE');
    await waitFor(() => expect(listFailedEvents).toHaveBeenCalled());
    expect(listFailedEvents).not.toHaveBeenCalledWith(expect.objectContaining({ reason: 'NOPE' }));
  });

  it('never promises to retry or recover anything', async () => {
    renderAt('/ingest-failures');
    await screen.findAllByText('no such device');
    expect(document.body.textContent ?? '').not.toMatch(/retry|recover/i);
  });

  it('is refused to a viewer holding only the read-only baseline, and fires no query', async () => {
    authorities = ['event:read', 'device:read', 'alarm:read'];
    renderAt('/ingest-failures');
    expect(await screen.findByText(/members who manage devices/)).toBeTruthy();
    expect(listFailedEvents).not.toHaveBeenCalled();
    expect(getFailedEventSummary).not.toHaveBeenCalled();
  });

  it('is refused to a member limited to some customers, even holding device:write', async () => {
    scopeAnchors = ['customer:acme'];
    renderAt('/ingest-failures');
    expect(await screen.findByText(/members who manage devices/)).toBeTruthy();
    expect(listFailedEvents).not.toHaveBeenCalled();
  });
});

const job = (status: string, detailCode: string, over: Record<string, unknown> = {}) => ({
  id: null,
  dryRun: true,
  truncated: false,
  complete: status !== 'PENDING',
  counts: [{ status, count: 1 }],
  items: [{ failureId: 'a3', status, detailCode, originalReason: 'DEVICE_NOT_FOUND', newReason: null }],
  ...over,
});
const live = (status: string, detailCode: string) => job(status, detailCode, { id: 'job-1', dryRun: false });

describe('replay', () => {
  const openPanel = async () => {
    renderAt('/ingest-failures');
    fireEvent.click(await screen.findByRole('button', { name: /Replay failed events/ }));
  };
  const button = (name: string) => screen.getByRole('button', { name }) as HTMLButtonElement;
  const confirmReplay = async () => {
    fireEvent.click(button('Replay'));
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Replay' }));
  };

  it.each([
    ['says no', () => getReplayAvailable.mockResolvedValue(false)],
    ['does not know the question', () => getReplayAvailable.mockRejectedValue(new Error('Cannot query field'))],
  ])('is absent, with no error, when the instance %s', async (_name, arrange) => {
    arrange();
    renderAt('/ingest-failures');
    await screen.findAllByText('no such device');
    await waitFor(() => expect(getReplayAvailable).toHaveBeenCalled());
    expect(screen.queryByRole('button', { name: /Replay/ })).toBeNull();
    expect(screen.queryByRole('checkbox')).toBeNull();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(listReplays).not.toHaveBeenCalled();
  });

  it('previews the ticked events, replays exactly those, and follows the job to its result', async () => {
    getReplayAvailable.mockResolvedValue(true);
    replayFailedEvents
      .mockResolvedValueOnce(job('WOULD_REPLAY', 'ELIGIBLE'))
      .mockResolvedValueOnce(live('PENDING', ''));
    getReplay.mockResolvedValue(live('REPLAYED', 'COMMITTED'));
    await openPanel();
    fireEvent.click(screen.getAllByRole('checkbox')[0]);
    expect(button('Replay').disabled).toBe(true);
    fireEvent.click(button('Preview'));
    await waitFor(() => expect(button('Replay').disabled).toBe(false));
    expect(replayFailedEvents).toHaveBeenLastCalledWith({ ids: ['a3'], limit: 1, dryRun: true });
    await confirmReplay();
    await waitFor(() =>
      expect(replayFailedEvents).toHaveBeenLastCalledWith({
        ids: ['a3'], limit: 1, dryRun: false, requestId: expect.stringMatching(/.{8,}/),
      }),
    );
    expect(await screen.findByText('In progress')).toBeTruthy();
    expect(await screen.findByText('Stored in history.', {}, { timeout: 4000 })).toBeTruthy();
    expect(getReplay).toHaveBeenCalledWith('job-1');
  });

  it('submits the previewed events, not the filter, and the same request when it is tried again', async () => {
    getReplayAvailable.mockResolvedValue(true);
    replayFailedEvents
      .mockResolvedValueOnce(job('WOULD_REPLAY', 'ELIGIBLE'))
      .mockRejectedValueOnce(new Error('network'))
      .mockResolvedValueOnce(live('REPLAYED', 'COMMITTED'));
    await openPanel();
    fireEvent.click(button('Preview'));
    await waitFor(() => expect(button('Replay').disabled).toBe(false));
    await confirmReplay();
    expect(await screen.findByRole('alert')).toBeTruthy();
    await confirmReplay();
    await waitFor(() => expect(replayFailedEvents).toHaveBeenCalledTimes(3));
    expect(replayFailedEvents.mock.calls[2]).toEqual(replayFailedEvents.mock.calls[1]);
    expect(replayFailedEvents.mock.calls[0][0].ids).toBeUndefined();
    expect(replayFailedEvents.mock.calls[1][0]).toEqual({
      ids: ['a3'], limit: 1, dryRun: false, requestId: expect.stringMatching(/.{8,}/),
    });
  });

  it('asks for a new preview when the choice changes, and offers no replay when nothing is eligible', async () => {
    getReplayAvailable.mockResolvedValue(true);
    replayFailedEvents
      .mockResolvedValueOnce(job('WOULD_REPLAY', 'ELIGIBLE'))
      .mockResolvedValueOnce(job('NOT_REPLAYABLE', 'SOME_NEW_CODE'));
    await openPanel();
    fireEvent.click(button('Preview'));
    await waitFor(() => expect(button('Replay').disabled).toBe(false));
    fireEvent.click(screen.getAllByRole('checkbox')[0]);
    await waitFor(() => expect(button('Replay').disabled).toBe(true));
    // the old preview answered for other events, so its results are gone
    expect(screen.queryByText(/^Will be tried again\./)).toBeNull();
    fireEvent.click(button('Preview'));
    // a code without wording is shown as it is
    expect(await screen.findByText('SOME_NEW_CODE')).toBeTruthy();
    expect(button('Replay').disabled).toBe(true);
  });

  it('reopens an earlier replay', async () => {
    getReplayAvailable.mockResolvedValue(true);
    listReplays.mockResolvedValue([
      { id: 'job-1', createdAt: '2027-01-01T00:00:00Z', requestedBy: 'ann', complete: true, counts: [{ status: 'DUPLICATE', count: 1 }] },
    ]);
    getReplay.mockResolvedValue(live('DUPLICATE', 'EVENT_ALREADY_STORED'));
    await openPanel();
    fireEvent.click(await screen.findByRole('button', { name: 'Show results' }));
    expect(await screen.findByText('The same event is already in history.')).toBeTruthy();
  });
});
