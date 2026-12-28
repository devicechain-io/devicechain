// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The rollout detail page under jsdom with the real i18n catalogs, API module, query documents
// and confirm dialog. Faked: the GraphQL transport, the auth claims and the area-status read.

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock, authorities } = vi.hoisted(() => ({
  gqlMock: vi.fn(),
  authorities: { value: [] as string[] },
}));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => gqlMock(...args) };
});
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { authorities: authorities.value } }),
}));
vi.mock('@/lib/capabilities', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/capabilities')>();
  return { ...actual, useAreaStatus: () => 'available' };
});

import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { formatDateTime } from '@/components/ui/date-time-value';
import { formatTime } from '@/lib/utils';
import RolloutDetailPage from './RolloutDetailPage';

function rollout(over: Record<string, unknown> = {}) {
  return {
    id: '1',
    token: 'spring',
    name: 'Spring wave',
    groupToken: 'fleet',
    groupVersion: 4,
    maxInFlight: 5,
    failureThreshold: 3,
    state: 'RUNNING',
    pauseReason: null,
    targetCount: 10,
    cohorts: [],
    currentCohort: 0,
    failureRate: null,
    haltSequence: 0,
    haltFailures: 0,
    haltSamples: 0,
    createdAt: '2026-10-01T10:00:00Z',
    createdBy: 'ops@example.com',
    startedAt: '2026-10-01T10:01:00Z',
    finishedAt: null,
    stateChangedBy: 'ops@example.com',
    stateChangedAt: '2026-10-01T10:01:00Z',
    artifact: { token: 'fw-2', name: 'gateway-fw', version: '2.0.0', component: 'firmware', state: 'AVAILABLE', trustStatus: 'SIGNED' },
    progress: { total: 10, pending: 3, inFlight: 4, succeeded: 2, failed: 1, unknown: 0, cancelled: 0, skipped: 0 },
    ...over,
  };
}

function cohortCounts(total: number, over: Record<string, number>) {
  return { total, pending: 0, inFlight: 0, succeeded: 0, failed: 0, unknown: 0, cancelled: 0, skipped: 0, ...over };
}

const staged = {
  cohorts: [
    { name: 'canary', deviceTokens: ['dev-1', 'dev-2'], percentage: 0, manualPromotion: true, progress: cohortCounts(2, { succeeded: 2 }) },
    { name: 'quarter', deviceTokens: [], percentage: 25, manualPromotion: true, progress: cohortCounts(5, { succeeded: 1, inFlight: 2, failed: 1, unknown: 1 }) },
    { name: 'everyone', deviceTokens: [], percentage: 100, manualPromotion: false, progress: cohortCounts(3, { pending: 3 }) },
  ],
};

const world = {
  rollout: rollout(),
  calls: [] as Array<{ op: string; vars: Record<string, unknown> }>,
};

function opName(doc: string): string {
  return /(?:query|mutation)\s+(\w+)/.exec(doc)?.[1] ?? '';
}

afterEach(cleanup);
beforeEach(() => {
  authorities.value = ['artifact:read', 'artifact:write'];
  world.rollout = rollout();
  world.calls = [];
  gqlMock.mockReset();
  gqlMock.mockImplementation((_area: string, doc: unknown, vars: Record<string, unknown>) => {
    const op = opName(String(doc));
    world.calls.push({ op, vars });
    switch (op) {
      case 'UpdateRollout':
        return Promise.resolve({ updateRollout: world.rollout });
      case 'UpdateRolloutTargets':
        return Promise.resolve({
          updateRolloutTargets: {
            results: [
              { cohort: 0, deviceToken: 'dev-1', outcome: 'SUCCEEDED', assignmentToken: 'asg-1', attemptState: 'UPDATED', skipCode: null, skipDetail: null, dispatchedAt: '2026-10-01T10:01:00Z' },
              { cohort: 1, deviceToken: 'dev-2', outcome: 'SKIPPED', assignmentToken: null, attemptState: null, skipCode: 'DEVICE_DISABLED', skipDetail: 'device "dev-2" is disabled', dispatchedAt: null },
            ],
            pagination: { pageStart: 1, pageEnd: 2, totalRecords: 2 },
          },
        });
      case 'PauseUpdateRollout':
        world.rollout = rollout({ state: 'PAUSED', pauseReason: 'OPERATOR' });
        return Promise.resolve({ pauseUpdateRollout: world.rollout });
      case 'ResumeUpdateRollout':
        world.rollout = rollout({ state: 'RUNNING' });
        return Promise.resolve({ resumeUpdateRollout: world.rollout });
      case 'PromoteUpdateRollout':
        world.rollout = rollout({ ...staged, state: 'RUNNING', currentCohort: 2 });
        return Promise.resolve({ promoteUpdateRollout: world.rollout });
      case 'ResumeHaltedUpdateRollout':
        world.rollout = rollout({ state: 'RUNNING', haltSequence: 3 });
        return Promise.resolve({ resumeHaltedUpdateRollout: world.rollout });
      case 'AbortUpdateRollout':
        world.rollout = rollout({ state: 'ABORTED' });
        return Promise.resolve({ abortUpdateRollout: world.rollout });
      case 'StartUpdateRollout':
        world.rollout = rollout({ state: 'RUNNING' });
        return Promise.resolve({ startUpdateRollout: world.rollout });
    }
    return Promise.reject(new Error('unexpected operation ' + op));
  });
});

function renderPage() {
  render(
    <ConfirmProvider>
      <MemoryRouter initialEntries={['/updates/rollouts/spring']}>
        <Routes>
          <Route path="/updates/rollouts/:token" element={<RolloutDetailPage />} />
        </Routes>
      </MemoryRouter>
    </ConfirmProvider>,
  );
}

const sent = (op: string) => world.calls.filter((c) => c.op === op);

describe('RolloutDetailPage', () => {
  it('shows the schedule and what the rollout waits for, and says so before it starts', async () => {
    const schedule = {
      startAt: '2027-03-05T09:30:00Z',
      waitingUntil: '2027-03-06T02:00:00Z',
      window: {
        timezone: 'Europe/Berlin',
        useDeviceTimezone: false,
        slots: [{ day: 'SATURDAY', start: '03:00', durationMinutes: 150 }],
        holidays: ['2027-12-25'],
      },
    };
    world.rollout = rollout(schedule);
    renderPage();
    expect(await screen.findByText('Waiting until ' + formatTime(schedule.waitingUntil))).toBeTruthy();
    const facts = screen.getByTestId('rollout-schedule').textContent;
    expect(facts).toContain('Europe/Berlin');
    expect(facts).toContain('2 h 30 min');
    expect(facts).toContain(formatDateTime('2027-12-25', 'date', 'en'));
    cleanup();

    world.rollout = rollout({ ...schedule, waitingUntil: null, state: 'DRAFT' });
    renderPage();
    expect(await screen.findByText(/they are told to update only when its schedule allows/)).toBeTruthy();
    fireEvent.click(await screen.findByRole('button', { name: 'Start' }));
    expect(await screen.findByText(/only when its schedule allows, up to 5 at once/)).toBeTruthy();
  });

  it('shows the facts, the counts and each device with its outcome or refusal', async () => {
    renderPage();
    expect(await screen.findByText('Spring wave')).toBeTruthy();
    expect(screen.getByText('fleet (version 4)')).toBeTruthy();
    const counts = screen.getByTestId('rollout-counts');
    expect(counts.textContent).toContain('In flight4');
    expect(counts.textContent).toContain('Succeeded2');
    const skipped = (await screen.findByText('dev-2')).closest('tr')!;
    expect(skipped.textContent).toContain('Skipped');
    expect(skipped.textContent).toContain('DEVICE_DISABLED');
    expect(screen.getByText('dev-1').closest('tr')!.textContent).toContain('Updated');
  });

  it('pauses a running rollout, and offers no Start or Resume while it runs', async () => {
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: /Pause/ }));
    await waitFor(() => expect(sent('PauseUpdateRollout')).toHaveLength(1));
    expect(sent('PauseUpdateRollout')[0].vars).toEqual({ token: 'spring' });
    expect(await screen.findByRole('button', { name: /Resume/ })).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Pause/ })).toBeNull();
  });

  it('aborts only after a confirmation that says in-flight devices are left to finish', async () => {
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: /Abort/ }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain('The 4 device(s) updating when this page was loaded are left to finish');
    expect(sent('AbortUpdateRollout')).toHaveLength(0);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Abort' }));
    await waitFor(() => expect(sent('AbortUpdateRollout')).toHaveLength(1));
    // An aborted rollout has no controls left.
    await waitFor(() => expect(screen.queryByRole('button', { name: /Abort/ })).toBeNull());
  });

  it('does not offer a plain Resume after a threshold pause: it asks for a higher threshold', async () => {
    world.rollout = rollout({ state: 'PAUSED', pauseReason: 'FAILURE_THRESHOLD',
      progress: { total: 10, pending: 5, inFlight: 0, succeeded: 2, failed: 2, unknown: 1, cancelled: 0, skipped: 0 } });
    renderPage();
    expect(await screen.findByText('Paused at its failure threshold')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /^Resume$/ })).toBeNull();
    const input = screen.getByLabelText('Failure threshold') as HTMLInputElement;
    expect(input.value).toBe('4'); // failed + unknown + 1
    fireEvent.change(input, { target: { value: '3' } });
    expect(screen.getByText('The new threshold must be more than 3.')).toBeTruthy();
    expect((screen.getByRole('button', { name: /Resume with this threshold/ }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(input, { target: { value: '6' } });
    fireEvent.click(screen.getByRole('button', { name: /Resume with this threshold/ }));
    await waitFor(() => expect(sent('ResumeUpdateRollout')).toHaveLength(1));
    expect(sent('ResumeUpdateRollout')[0].vars).toEqual({ token: 'spring', failureThreshold: 6 });
  });

  it('lists the cohort plan and marks done, current and upcoming cohorts', async () => {
    world.rollout = rollout({ ...staged, state: 'PAUSED', pauseReason: 'COHORT_READY', currentCohort: 1 });
    renderPage();
    const panel = (await screen.findByText('Stages and safety gates')).closest('section') ?? document.body;
    expect(screen.getByTestId('cohort-current').textContent).toContain('Stage 2 of 3: quarter');
    expect(screen.getByTestId('cohort-current').textContent).toContain('Stage complete, ready to continue');
    expect(within(panel as HTMLElement).getByText('Complete')).toBeTruthy();
    expect(within(panel as HTMLElement).getByText('Current')).toBeTruthy();
    expect(within(panel as HTMLElement).getByText('Upcoming')).toBeTruthy();
    expect(within(panel as HTMLElement).getByText('Up to 25% of the fleet')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /^Resume$/ })).toBeNull();
  });

  it('shows each cohort its own counts and no longer claims the counts are rollout-wide', async () => {
    world.rollout = rollout({ ...staged, state: 'RUNNING', currentCohort: 1 });
    renderPage();
    await screen.findByText('Stages and safety gates');
    const row = (i: number) => screen.getByTestId(`cohort-counts-${i}`).closest('tr') as HTMLElement;
    const cells = (i: number) => within(row(i)).getAllByRole('cell').map((c) => c.textContent);
    // #, name, size, promotion, status, devices, updated, in flight, pending, failed or unknown
    expect(cells(0).slice(5)).toEqual(['2', '2', '0', '0', '0']);
    expect(cells(1).slice(5)).toEqual(['5', '1', '2', '0', '2']);
    expect(cells(2).slice(5)).toEqual(['3', '0', '0', '3', '0']);
    expect(screen.queryByText(/cover every device in the rollout/)).toBeNull();
  });

  it('filters the devices table by cohort with criteria.cohort', async () => {
    world.rollout = rollout({ ...staged, state: 'RUNNING', currentCohort: 1 });
    renderPage();
    await screen.findByText('dev-1');
    const targetCalls = () => world.calls.filter((c) => c.op === 'UpdateRolloutTargets');
    expect((targetCalls()[targetCalls().length - 1].vars.criteria as Record<string, unknown>).cohort).toBeUndefined();
    fireEvent.click(screen.getByRole('button', { name: /Filter devices by stage/ }));
    fireEvent.click(await screen.findByRole('button', { name: '2 · quarter' }));
    await waitFor(() => expect((targetCalls()[targetCalls().length - 1].vars.criteria as Record<string, unknown>).cohort).toBe(1));
  });

  it('promotes with the cohort on screen as expectedCohort and no override', async () => {
    world.rollout = rollout({ ...staged, state: 'PAUSED', pauseReason: 'COHORT_READY', currentCohort: 1 });
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: /Continue to the next stage/ }));
    await waitFor(() => expect(sent('PromoteUpdateRollout')).toHaveLength(1));
    expect(sent('PromoteUpdateRollout')[0].vars).toEqual({ token: 'spring', expectedCohort: 1 });
  });

  it('shows a stale-promotion refusal from the service instead of advancing', async () => {
    world.rollout = rollout({ ...staged, state: 'PAUSED', pauseReason: 'COHORT_READY', currentCohort: 0 });
    const base = gqlMock.getMockImplementation()!;
    gqlMock.mockImplementation((area: string, doc: unknown, vars: Record<string, unknown>) =>
      opName(String(doc)) === 'PromoteUpdateRollout'
        ? Promise.reject(new Error('expected cohort 0 but the rollout is at cohort 1'))
        : base(area, doc, vars),
    );
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: /Continue to the next stage/ }));
    expect(await screen.findByText(/expected cohort 0/)).toBeTruthy();
  });

  it('needs a confirmation before promoting past failures, and only then sets overrideFailure', async () => {
    world.rollout = rollout({
      ...staged,
      state: 'PAUSED',
      pauseReason: 'COHORT_FAILED',
      currentCohort: 0,
      progress: { total: 10, pending: 8, inFlight: 0, succeeded: 1, failed: 1, unknown: 0, cancelled: 0, skipped: 0 },
    });
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: /Continue despite failures/ }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog.textContent).toContain('1 device(s) in this stage failed');
    expect(sent('PromoteUpdateRollout')).toHaveLength(0);
    // Dismissing the dialog promotes nothing.
    fireEvent.click(within(dialog).getByRole('button', { name: /Cancel/ }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(sent('PromoteUpdateRollout')).toHaveLength(0);

    fireEvent.click(screen.getByRole('button', { name: /Continue despite failures/ }));
    const again = await screen.findByRole('dialog');
    fireEvent.click(within(again).getByRole('button', { name: /Continue despite failures/ }));
    await waitFor(() => expect(sent('PromoteUpdateRollout')).toHaveLength(1));
    expect(sent('PromoteUpdateRollout')[0].vars).toEqual({ token: 'spring', expectedCohort: 0, overrideFailure: true });
  });

  it('overrides a failure-rate halt only after confirmation, naming the halt it saw', async () => {
    world.rollout = rollout({
      state: 'PAUSED',
      pauseReason: 'FAILURE_RATE',
      failureRate: { percentage: 20, windowSeconds: 600, minimumSamples: 5 },
      haltSequence: 2,
      haltFailures: 3,
      haltSamples: 10,
    });
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: /Override failure-rate halt and resume/ }));
    const dialog = await screen.findByRole('dialog');
    expect(sent('ResumeHaltedUpdateRollout')).toHaveLength(0);
    fireEvent.click(within(dialog).getByRole('button', { name: /Override failure-rate halt and resume/ }));
    await waitFor(() => expect(sent('ResumeHaltedUpdateRollout')).toHaveLength(1));
    expect(sent('ResumeHaltedUpdateRollout')[0].vars).toEqual({ token: 'spring', haltSequence: 2 });
    expect(screen.queryByRole('button', { name: /^Resume$/ })).toBeNull();
  });

  it('offers a plain Resume (not Promote) to a COHORT_FAILED pause only alongside the override', async () => {
    world.rollout = rollout({ ...staged, state: 'PAUSED', pauseReason: 'COHORT_FAILED' });
    renderPage();
    expect(await screen.findByRole('button', { name: /^Resume$/ })).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Continue to the next stage/ })).toBeNull();
  });

  it('gives a reader the cohort plan but no promote or override controls', async () => {
    authorities.value = ['artifact:read'];
    world.rollout = rollout({ ...staged, state: 'PAUSED', pauseReason: 'COHORT_READY' });
    renderPage();
    expect(await screen.findByText('Stages and safety gates')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /^Continue/ })).toBeNull();
  });

  it('starts a draft after confirmation and shows no device table before the start', async () => {
    world.rollout = rollout({ state: 'DRAFT', startedAt: null, groupVersion: null,
      progress: { total: 0, pending: 0, inFlight: 0, succeeded: 0, failed: 0, unknown: 0, cancelled: 0, skipped: 0 } });
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: /Start/ }));
    expect(sent('UpdateRolloutTargets')).toHaveLength(0);
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Start' }));
    await waitFor(() => expect(sent('StartUpdateRollout')).toHaveLength(1));
  });

  it('gives a reader no controls', async () => {
    authorities.value = ['artifact:read'];
    renderPage();
    expect(await screen.findByText('Spring wave')).toBeTruthy();
    for (const name of [/Pause/, /Abort/, /Start/, /Resume/]) {
      expect(screen.queryByRole('button', { name })).toBeNull();
    }
  });

  it('says so when the tenant has no such rollout', async () => {
    world.rollout = null as unknown as ReturnType<typeof rollout>;
    renderPage();
    expect(await screen.findByText(/Nothing with the ID “spring” was found/)).toBeTruthy();
  });
});
