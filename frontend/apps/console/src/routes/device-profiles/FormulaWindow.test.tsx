// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A formula with a time window (Preview) works on stored readings only. The editor must say so
// instead of showing a failed sample, keep the history run usable, and never pass an estimate or
// a gap off as a value; the saved metric must not claim that arriving readings compute it.
import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { GraphQLRequestError } from '@devicechain/client';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => gqlMock(...args) };
});

vi.mock('@/auth/AuthProvider', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  useAuth: () => ({ tenant: null, identity: null, authorities: [], can: () => true, claims: { authorities: [] } }),
}));

import { FormulaEditor } from './FormulaEditor';
import { deviceProfileResource } from './resource';
import '@/i18n/lazy/entities';

afterEach(cleanup);
beforeEach(() => {
  void i18n.changeLanguage('en');
  gqlMock.mockReset();
});

const AVERAGE = 'window.avg(temp, "15m")';
const verdict = (expression: string) => ({
  testMetricFormula: expression.includes('window.avg')
    ? {
        compileError: null, value: null, skippedReason: 'history_only', inputs: ['temp'], chain: [], measuredInputs: ['temp'],
        constants: [], warnings: ['Preview: this average can be tried on stored readings', 'units are not converted'], estimatedCost: 7,
      }
    : { compileError: null, value: '40', skippedReason: null, inputs: ['temp'], chain: [], measuredInputs: ['temp'], constants: [], warnings: [], estimatedCost: 3 },
});
const refused = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);
const sample = (value: string | null, skippedReason: string | null = null) => ({
  occurredTime: '2026-12-16T12:00:00Z', eventId: String(value), inputs: [{ key: 'temp', value: '40' }], value, skippedReason,
});
const answered = (over: object = {}) => ({
  calculatedEvents: { samples: [sample('30')], computed: 1, skipped: [], inputDecimalPlaces: 8, windowEstimate: 'server text', ...over },
});

function install(history: () => unknown = answered, test: (e: string) => unknown = verdict) {
  gqlMock.mockImplementation(async (_svc: string, doc: string, vars: { expression: string }) => {
    const d = String(doc);
    if (d.includes('query LiveAveragesEnabled')) return { liveAveragesEnabled: false };
    if (d.includes('query TestMetricFormula')) return test(vars.expression);
    if (d.includes('query MetricDefinitions')) {
      return { metricDefinitions: {
        results: [
          { token: 'temp', metricKey: 'temp', dataType: 'DOUBLE', calculated: false, historyOnly: null },
          { token: 'mean', metricKey: 'mean', dataType: 'DOUBLE', calculated: true, historyOnly: true },
          { token: 'twice', metricKey: 'twice', dataType: 'DOUBLE', calculated: true, historyOnly: false },
        ],
        pagination: { totalRecords: 3 },
      } };
    }
    if (d.includes('query Calculated')) return history();
    return {};
  });
}
const sentHistory = () => gqlMock.mock.calls.map(([, d]) => String(d)).filter((d) => d.includes('query Calculated'));

const editor = (expression: string) => (
  <FormulaEditor profileToken="p" metricKey="mean" dataType="DOUBLE" minValue="" maxValue="" expression={expression} onChange={vi.fn()} />
);
async function run() {
  fireEvent.change(await screen.findByLabelText('Device ID'), { target: { value: 'boiler-1' } });
  fireEvent.click(screen.getByRole('button', { name: 'Run on history' }));
}

describe('a formula with a time window', () => {
  it('explains itself in place of the sample, and runs on stored readings', async () => {
    install();
    render(editor(AVERAGE));
    expect(await screen.findByText(/cannot be published/)).toBeTruthy();
    expect(screen.queryByLabelText('temp')).toBeNull();
    expect(screen.queryByTestId('formula-outcome')).toBeNull();
    expect(screen.queryByText(/^Preview: this average/)).toBeNull(); // said above, translated
    expect(screen.getByText('units are not converted')).toBeTruthy();

    await run();
    expect((await screen.findByTestId('formula-history-estimate')).textContent).toMatch(/an estimate.*more than 1,024 readings/);
    expect(screen.queryByText(/when the reading arrives/)).toBeNull(); // nothing is stored for an average
    expect(screen.getByText(/→ 30/)).toBeTruthy();
    expect(sentHistory()[0]).toContain('windowEstimate');
  });

  it('shows a point without a value by its reason, never as a number', async () => {
    install(() => answered({ samples: [sample(null, 'range')], computed: 0, skipped: [{ reason: 'range', count: 1 }] }));
    render(editor(AVERAGE));
    await run();
    expect((await screen.findByTestId('formula-history-tally')).textContent).toContain('1 sample, 0 with a value');
    expect(screen.getByText(/→ No value: the result is outside/)).toBeTruthy();
  });

  it('does not say the device was silent when every point was left out', async () => {
    install(() => answered({ samples: [], computed: 0 }));
    render(editor(AVERAGE));
    await run();
    expect(await screen.findByText(/No average can be shown for this range/)).toBeTruthy();
    expect(screen.queryByText(/No readings of this formula/)).toBeNull();
  });

  it('says that the history service is still upgrading, without a second request', async () => {
    install(() => { throw refused('Cannot query field "windowEstimate" on type "CalculatedEventsResult".'); });
    render(editor(AVERAGE));
    await run();
    expect(await screen.findByText(/available after the upgrade finishes/)).toBeTruthy();
    expect(sentHistory()).toHaveLength(1);
  });

  it('shows any other refusal as it is', async () => {
    install(() => { throw refused('forbidden'); });
    render(editor(AVERAGE));
    await run();
    expect(await screen.findByText(/forbidden/)).toBeTruthy();
    expect(sentHistory()).toHaveLength(1);
  });

  it('keeps the verdict of the current draft when an older answer arrives last', async () => {
    let late: (v: unknown) => void = () => {};
    install(answered, (e) => (e === AVERAGE ? new Promise((r) => { late = r; }) : verdict(e)));
    const view = render(editor(AVERAGE));
    await waitFor(() => expect(gqlMock).toHaveBeenCalled(), { timeout: 2000 });
    view.rerender(editor('temp * 2.0'));
    expect((await screen.findByTestId('formula-outcome', {}, { timeout: 2000 })).textContent).toContain('40');
    late(verdict(AVERAGE));
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByTestId('formula-history-only')).toBeNull();
    await run();
    await waitFor(() => expect(sentHistory()).toHaveLength(1));
    // An ordinary formula must keep working on a history service that has not been upgraded.
    expect(sentHistory()[0]).not.toContain('windowEstimate');
  });
});

describe('the saved metric', () => {
  const tab = deviceProfileResource.detailTabs!.find((x) => x.label === 'entities:deviceProfileMetricsTab')!;

  it('is marked as working on stored readings only', async () => {
    install();
    render(<ConfirmProvider>{tab.render({ token: 'p' } as never, () => {})}</ConfirmProvider>);
    expect(await screen.findAllByText('History only')).toHaveLength(1);
    expect(screen.getAllByText('Calculated')).toHaveLength(1); // `twice`, which readings do compute
  });
});
