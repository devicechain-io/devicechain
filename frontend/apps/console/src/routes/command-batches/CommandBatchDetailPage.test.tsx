// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Runs under jsdom (set globally in vite.config.ts), with the real i18n catalogs, the
// real API module and the real query documents. Only the GraphQL transport is faked, so
// the variables asserted below are the variables that would go on the wire.
//
// 🔴🔴 WHY THIS FILE EXISTS. A batch carries its refusals TWICE, and the two shapes are
// not the same set: `refusalCounts` is exact per code, while `refusals` is a SAMPLE
// capped at 100 devices per code. A panel that counts the sample tells an operator that
// 100 devices were refused when 4,312 were — and the 4,212 it did not mention are
// exactly the devices that never received the command. Nothing about the screen would
// look wrong. So the capped case is asserted here, in the numbers an operator reads.

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { Link, MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock, toastMock } = vi.hoisted(() => ({ gqlMock: vi.fn(), toastMock: vi.fn() }));

// The page carries a cancel action now, which reads the caller's authorities. These tests
// are about what the RECORD says, so the claims are a fixture — the gate itself is
// exercised in CancelBatchAction.test.tsx.
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { authorities: ['command:read', 'command:write'] } }),
}));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => gqlMock(...args) };
});

// The header's CopyToken chip reports a clipboard failure through the toast; stubbing it
// keeps the page free of a provider it does not otherwise need.
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: toastMock }) }));

import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import CommandBatchDetailPage from './CommandBatchDetailPage';

afterEach(cleanup);
beforeEach(() => {
  gqlMock.mockReset();
  toastMock.mockReset();
});

interface Refusal {
  deviceToken: string;
  code: string;
  reason: string;
}

function batch(over: Record<string, unknown> = {}) {
  return {
    id: 'id-1',
    token: 'batch-1',
    createdAt: '2026-08-12T12:00:00Z',
    name: 'reboot',
    payload: '{"delaySeconds":30}',
    targetKind: 'GROUP',
    groupToken: 'north-hvac',
    groupVersion: 3,
    allowPartial: true,
    resolved: 10,
    accepted: 8,
    refusals: [] as Refusal[],
    refusalCounts: [] as { code: string; count: number }[],
    cancelledAt: null,
    cancelledCount: null,
    retryOf: null,
    retries: [],
    ...over,
  };
}

function commandRow(deviceToken: string, status = 'QUEUED') {
  return {
    id: `id-${deviceToken}`,
    token: `tok-${deviceToken}`,
    deviceToken,
    name: 'reboot',
    payload: null as string | null,
    status,
    queuedTime: '2026-08-12T12:00:00Z',
    sentTime: null,
    respondedTime: null,
    expiresAt: null,
    dispatchAfter: null as string | null,
    maintenanceWindowToken: null as string | null,
    responsePayload: null as string | null,
    error: null as string | null,
  };
}

// Answers dispatch on the DOCUMENT: the page reads the batch record and its command rows
// with two different operations against the same service.
function respondWith(
  found: ReturnType<typeof batch> | null,
  commands: ReturnType<typeof commandRow>[] = [],
) {
  gqlMock.mockImplementation((_service: string, document: unknown) => {
    if (String(document).includes('query CommandBatchesByToken')) {
      return Promise.resolve({ commandBatchesByToken: found ? [found] : [] });
    }
    return Promise.resolve({
      commands: {
        results: commands,
        pagination: { pageStart: 1, pageEnd: commands.length, totalRecords: commands.length },
      },
    });
  });
}

function renderPage(token = 'batch-1') {
  render(
    // The cancel action confirms before it writes, and useConfirm requires the provider.
    <ConfirmProvider>
      <MemoryRouter initialEntries={[`/command-batches/${token}`]}>
        <Routes>
          <Route path="/command-batches/:token" element={<CommandBatchDetailPage />} />
        </Routes>
      </MemoryRouter>
    </ConfirmProvider>,
  );
}

/** The variables of the most recent `commands` query that fetched the ROWS TABLE. */
function lastCommandsCriteria(): Record<string, unknown> {
  // 🔴 The `statuses` calls are excluded, and that is not tidiness. The cancel action reads
  // a still-held COUNT with the same document, narrowed by `statuses` — so "the last
  // Commands call" is no longer the table's, and a naive tail would assert the criteria of
  // a query these tests are not about.
  //
  // Indexed rather than .at(-1): the console's tsconfig lib predates ES2022, so `.at`
  // type-checks nowhere here even though vitest transpiles it happily.
  const commandsCalls = gqlMock.mock.calls.filter(
    (c) =>
      String(c[1]).includes('query Commands') &&
      (c[2] as { criteria: Record<string, unknown> }).criteria.statuses === undefined,
  );
  const call = commandsCalls[commandsCalls.length - 1];
  if (!call) throw new Error('the batch’s command rows were never queried');
  return (call[2] as { criteria: Record<string, unknown> }).criteria;
}

describe('CommandBatchDetailPage refusals', () => {
  // 🔴🔴 THE ONE THAT MATTERS.
  it('reports the exact refusal count, not the size of the capped sample', async () => {
    const sample = Array.from({ length: 100 }, (_, i) => ({
      deviceToken: `dev-${i}`,
      code: 'DEVICE_NOT_FOUND',
      reason: 'device is not registered',
    }));
    respondWith(
      batch({
        resolved: 4400,
        accepted: 88,
        refusals: sample,
        refusalCounts: [{ code: 'DEVICE_NOT_FOUND', count: 4312 }],
      }),
    );

    renderPage();

    // The EXACT total leads, and it is the count — not the 100 names below it.
    expect(await screen.findByText('4,312 devices refused')).toBeTruthy();
    // …and the sample is labelled as a sample, naming both numbers so the gap is visible.
    expect(
      screen.getByText(
        'Showing 100 of 4,312 refused devices — the list of names is capped, the total is exact.',
      ),
    ).toBeTruthy();
    // 🔴 The defect stated directly: the sample size must never be presented as the
    // number of refused devices.
    expect(screen.queryByText('100 devices refused')).toBeNull();
  });

  // The counterweight. A panel that ALWAYS said "showing N of M" would pass the test
  // above and lie in the far more common small-batch case, where the sample is complete.
  it('does not claim a cap when the sample names every refused device', async () => {
    respondWith(
      batch({
        resolved: 10,
        accepted: 8,
        refusals: [
          { deviceToken: 'dev-a', code: 'COMMAND_NOT_IN_VOCABULARY', reason: 'not published' },
          { deviceToken: 'dev-b', code: 'COMMAND_NOT_IN_VOCABULARY', reason: 'not published' },
        ],
        refusalCounts: [{ code: 'COMMAND_NOT_IN_VOCABULARY', count: 2 }],
      }),
    );

    renderPage();

    expect(await screen.findByText('2 devices refused')).toBeTruthy();
    expect(screen.getByText('Showing all 2 refused devices.')).toBeTruthy();
    expect(screen.queryByText(/the list of names is capped/)).toBeNull();
    // The code and the client-safe reason are the backend's own strings, English by
    // policy, and are rendered verbatim rather than translated or prettified.
    expect(screen.getAllByText('COMMAND_NOT_IN_VOCABULARY').length).toBeGreaterThan(0);
    expect(screen.getAllByText('not published').length).toBe(2);
  });

  it('says so plainly when nobody was refused', async () => {
    respondWith(batch({ resolved: 8, accepted: 8 }));

    renderPage();

    expect(
      await screen.findByText('Every device the target resolved to was accepted.'),
    ).toBeTruthy();
  });
});

describe('CommandBatchDetailPage summary', () => {
  // The three numbers are otherwise just three numbers. Stating the identity is what
  // makes the record self-auditing on screen.
  it('states the arithmetic that ties resolved to accepted and refused', async () => {
    respondWith(
      batch({
        resolved: 4400,
        accepted: 88,
        refusalCounts: [
          { code: 'DEVICE_NOT_FOUND', count: 4312 },
          { code: 'HELD_CEILING_EXCEEDED', count: 0 },
        ],
      }),
    );

    renderPage();

    expect(
      await screen.findByText('resolved = accepted + refused — 4400 = 88 + 4312'),
    ).toBeTruthy();
    // The stored-vs-live distinction is on screen too: these are facts about the moment
    // the batch fired, and the present tense lives in the Commands panel.
    expect(screen.getByText(/stored facts about the moment the batch fired/)).toBeTruthy();
  });

  it('carries the identity, target and partial-fan-out decision in the header', async () => {
    respondWith(batch({ allowPartial: false }));

    renderPage();

    expect(await screen.findByText('reboot')).toBeTruthy();
    expect(screen.getByText('north-hvac @ v3')).toBeTruthy();
    expect(screen.getByText('Group')).toBeTruthy();
    // allowPartial is stated either way — its absence must not read as "unset", because
    // it decided whether a physical actuation could reach part of a fleet.
    expect(screen.getByText('All or nothing')).toBeTruthy();
    // The token is the id everything references, so it rides the title line as a chip.
    expect(screen.getByRole('button', { name: 'Copy batch-1 to clipboard' })).toBeTruthy();
  });

  it('shows the payload read-only, and says when there is none', async () => {
    respondWith(batch());
    renderPage();

    const payload = await screen.findByLabelText('Payload');
    expect((payload as HTMLTextAreaElement).value).toBe('{"delaySeconds":30}');
    expect((payload as HTMLTextAreaElement).readOnly).toBe(true);

    cleanup();
    respondWith(batch({ payload: null }));
    renderPage();
    expect(await screen.findByText('No payload.')).toBeTruthy();
  });

  it('reports an unknown batch rather than an empty page', async () => {
    respondWith(null);

    renderPage('nope');

    expect(await screen.findByText(/Nothing with the ID “nope” was found/)).toBeTruthy();
  });
});

describe('CommandBatchDetailPage commands', () => {
  // 🔴🔴 THE OTHER ONE THAT MATTERS. Without the batchToken criterion this panel lists
  // the TENANT'S commands — every command to every device — under the heading of this
  // batch. It would look entirely plausible: real rows, real statuses, wrong batch.
  it('asks only for the commands this batch created', async () => {
    // The token comes from the LOADED RECORD, not the URL, so the fixture names it.
    respondWith(batch({ token: 'batch-77' }), [commandRow('dev-a')]);

    renderPage('batch-77');

    await waitFor(() => expect(lastCommandsCriteria().batchToken).toBe('batch-77'));
    expect(lastCommandsCriteria().deviceToken).toBeUndefined();
    expect(lastCommandsCriteria().pageNumber).toBe(1);
  });

  // 🔴 ADMITTED ORDER, NOT SORTED. The rows arrive in the order the caller named the
  // devices in — which is the order a partially-admitted batch admitted them in — so
  // page 1 is the head of the batch. Any client-side sort destroys that.
  it('renders the rows in the order the service returned them', async () => {
    respondWith(batch(), [
      commandRow('zeta', 'SUCCESSFUL'),
      commandRow('alpha', 'FAILED'),
      commandRow('mike', 'QUEUED'),
    ]);

    renderPage();

    await screen.findByText('zeta');
    const devices = screen
      .getAllByRole('row')
      // Skip the header row, which has no device cell.
      .filter((r) => within(r).queryByText(/zeta|alpha|mike/))
      .map((r) => r.textContent ?? '');
    expect(devices[0]).toContain('zeta');
    expect(devices[1]).toContain('alpha');
    expect(devices[2]).toContain('mike');
  });

  it('shows each command’s live status', async () => {
    respondWith(batch(), [commandRow('dev-a', 'HELD'), commandRow('dev-b', 'SUCCESSFUL')]);

    renderPage();

    expect(await screen.findByText('Held')).toBeTruthy();
    expect(screen.getByText('Successful')).toBeTruthy();
  });

  it('says so when the batch has no command rows to show', async () => {
    respondWith(batch(), []);

    renderPage();

    expect(await screen.findByText('No commands match.')).toBeTruthy();
  });
});

describe('CommandBatchDetailPage CSV export', () => {
  // The export must page the SAME filtered query with its own page size (not the table's
  // page), and write exactly the panel's columns — the command payload is not one of them.
  it('exports every command for the status filter in force, in the panel’s columns', async () => {
    const blobs: Blob[] = [];
    URL.createObjectURL = vi.fn((b: Blob) => {
      blobs.push(b);
      return 'blob:x';
    });
    URL.revokeObjectURL = vi.fn();
    const failed = { ...commandRow('dev-a', 'FAILED'), payload: '{"secret":"p"}', error: 'timeout' };
    respondWith(batch(), [failed]);

    renderPage();
    await screen.findByText('dev-a');
    fireEvent.click(screen.getByRole('button', { name: /Any status/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Failed' }));
    await waitFor(() => expect(lastCommandsCriteria().status).toBe('FAILED'));
    fireEvent.click(screen.getByRole('button', { name: /export csv/i }));
    await waitFor(() => expect(blobs).toHaveLength(1));

    const exportCall = gqlMock.mock.calls
      .map((c) => (c[2] as { criteria?: Record<string, unknown> } | undefined)?.criteria)
      .find((c) => c?.pageSize === 500);
    expect(exportCall).toMatchObject({ batchToken: 'batch-1', pageNumber: 1, status: 'FAILED' });
    const text = new TextDecoder().decode(new Uint8Array(await blobs[0].arrayBuffer()).slice(3));
    expect(text).toBe(
      'Token,Device,Status,Queued,Result,Outcome\r\n' +
        'tok-dev-a,dev-a,FAILED,2026-08-12T12:00:00.000Z,timeout,\r\n',
    );
  });
});

describe('CommandBatchDetailPage maintenance-window hold', () => {
  it('states the stored waiting count, and the rows that are still waiting', async () => {
    const future = new Date(Date.now() + 36 * 3600 * 1000).toISOString();
    respondWith(batch({ waiting: 3 }), [
      { ...commandRow('dev-a'), dispatchAfter: future, maintenanceWindowToken: 'night' },
      { ...commandRow('dev-b'), dispatchAfter: '2020-01-01T00:00:00Z', maintenanceWindowToken: 'night' },
    ]);
    renderPage();
    expect(await screen.findByTestId('batch-waiting')).toBeTruthy();
    expect(screen.getByTestId('batch-waiting').textContent).toBe(
      '3 of 8 waiting for a maintenance window when this batch fired.',
    );
    // Only the row whose window has not opened yet carries the note.
    await screen.findByText('dev-a');
    const notes = screen.getAllByTestId('command-waiting');
    expect(notes).toHaveLength(1);
    fireEvent.focus(notes[0]);
    expect(screen.getByRole('tooltip').textContent).toBe('Maintenance window: night');
    expect(notes[0].textContent).toMatch(/^Waiting for maintenance window until /);
  });

  it('says nothing about waiting for a batch from before windows existed (null, not zero)', async () => {
    respondWith(batch({ waiting: null }), [commandRow('dev-a')]);
    renderPage();
    await screen.findByText('dev-a');
    expect(screen.queryByTestId('batch-waiting')).toBeNull();
    expect(screen.queryByTestId('command-waiting')).toBeNull();
  });
});

describe('detail token changes', () => {
  it.each([false, true])('drops the previous batch while its retry loads (failure=%s)', async (fail) => {
    let resolve!: (value: unknown) => void;
    let reject!: (error: Error) => void;
    const pending = new Promise((yes, no) => { resolve = yes; reject = no; });
    gqlMock.mockImplementation((_service: string, document: unknown, variables: { tokens?: string[] }) => {
      if (String(document).includes('query CommandBatchesByToken')) {
        return variables.tokens?.[0] === 'batch-2' ? pending : Promise.resolve({
          commandBatchesByToken: [batch({ retries: ['batch-2'] })],
        });
      }
      return Promise.resolve({ commands: { results: [], pagination: { pageStart: 0, pageEnd: 0, totalRecords: 0 } } });
    });
    render(<ConfirmProvider><MemoryRouter initialEntries={['/command-batches/batch-1']}>
      <Link to="/command-batches/batch-2">Next batch</Link>
      <Routes><Route path="/command-batches/:token" element={<CommandBatchDetailPage />} /></Routes>
    </MemoryRouter></ConfirmProvider>);
    await screen.findByText('Summary');
    fireEvent.click(screen.getByRole('button', { name: /Retry/ }));
    await screen.findByText('Retry unsuccessful devices');
    fireEvent.click(screen.getByRole('link', { name: 'Next batch' }));
    await waitFor(() => expect(screen.queryByText('Summary')).toBeNull());
    expect(screen.queryByRole('button', { name: /Retry/ })).toBeNull();
    if (fail) {
      reject(new Error('offline'));
      await screen.findByText('Failed to load data.');
      expect(screen.queryByText('Summary')).toBeNull();
    } else {
      resolve({ commandBatchesByToken: [batch({ token: 'batch-2', name: 'retry command' })] });
      await screen.findByText('retry command');
      expect(screen.queryByText('Retry unsuccessful devices')).toBeNull();
    }
  });
});
