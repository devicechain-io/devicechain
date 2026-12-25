// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Runs under jsdom with the real i18n catalogs; only the GraphQL transport is faked.
//
// What this file pins: a formula with time functions shows one input per function, sends what is
// typed under the function as the server wrote it, asks for no sample value of a metric read only
// through a window, and still runs its history over that metric.
import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => gqlMock(...args) };
});

import { FormulaEditor } from './FormulaEditor';

const AVG = 'window.avg(hum, "10m")';

afterEach(cleanup);
beforeEach(() => {
  void i18n.changeLanguage('en');
  gqlMock.mockReset();
});

function install(measuredInputs: string[]) {
  const formulaCalls: Record<string, unknown>[] = [];
  const historyCalls: Record<string, unknown>[] = [];
  gqlMock.mockImplementation((_svc: string, doc: string, vars: Record<string, unknown>) => {
    const d = String(doc);
    if (d.includes('query TestMetricFormula')) {
      formulaCalls.push(vars);
      return Promise.resolve({
        testMetricFormula: {
          compileError: null,
          value: null,
          skippedReason: 'missing_input',
          inputs: [...measuredInputs, 'hum'],
          chain: [],
          measuredInputs,
          constants: [],
          windows: [AVG],
          warnings: [],
          estimatedCost: 9,
        },
      });
    }
    if (d.includes('query MetricDefinitions')) {
      const metric = (k: string) => ({ token: k, metricKey: k, dataType: 'DOUBLE', calculated: false, expression: null });
      return Promise.resolve({
        metricDefinitions: { results: [metric('temp'), metric('hum')], pagination: { totalRecords: 2 } },
      });
    }
    if (d.includes('query CalculatedEvents')) {
      historyCalls.push(vars);
      const sample = {
        eventId: 'e1',
        occurredTime: '2027-01-01T00:00:00Z',
        inputs: [],
        value: null,
        skippedReason: 'missing_input',
      };
      return Promise.resolve({
        calculatedEvents: {
          samples: [sample],
          computed: 0,
          skipped: [{ reason: 'missing_input', count: 1 }],
          inputDecimalPlaces: 8,
        },
      });
    }
    return Promise.resolve({});
  });
  return { formulaCalls, historyCalls };
}

function renderEditor(expression: string) {
  render(
    <FormulaEditor
      profileToken="meter"
      metricKey="rise"
      dataType="DOUBLE"
      minValue=""
      maxValue=""
      expression={expression}
      onChange={vi.fn()}
    />,
  );
}

it('shows an input per time function and sends what is typed for it', async () => {
  const { formulaCalls } = install(['temp']);
  renderEditor(`temp - ${AVG}`);
  fireEvent.change(await screen.findByLabelText(AVG), { target: { value: ' 40 ' } });
  expect(screen.getByLabelText('temp')).toBeTruthy();
  expect(screen.queryByLabelText('hum')).toBeNull();
  await waitFor(() => {
    expect(formulaCalls[formulaCalls.length - 1].windows).toEqual([{ key: AVG, value: '40' }]);
  });
});

it('asks for no sample when every metric is read through a window, and runs the history over them', async () => {
  const { historyCalls } = install([]);
  renderEditor(AVG);
  fireEvent.change(await screen.findByLabelText('Device token'), { target: { value: 'meter-001' } });
  expect(screen.queryByLabelText('hum')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Run on history' }));
  await waitFor(() => expect(historyCalls).toHaveLength(1));
  expect(historyCalls[0].inputs).toEqual([{ key: 'hum', dataType: 'DOUBLE' }]);
  await screen.findByTestId('formula-history-result');
  // The reading did not have to carry hum: its window was empty, and nothing says hum was lacking.
  expect(screen.queryByTestId('formula-history-lacked')).toBeNull();
});
