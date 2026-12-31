// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The average form writes the call the server's compiler accepts, and the notice says of THIS
// instance whether such a profile can be published, also while a service is still the older one.
import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { GraphQLRequestError } from '@devicechain/client';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => gqlMock(...args),
}));

import { AverageNotice, averageCall, withAverage } from './FormulaAverage';
import { FormulaEditor } from './FormulaEditor';

afterEach(cleanup);
const metric = (metricKey: string, dataType: string, calculated = false) => ({ token: metricKey, metricKey, dataType, calculated, historyOnly: null });
const usage = { readings: 1200, readingsAllowed: 262144, windows: 3, windowsAllowed: 32768, overLimit: 0, noRoom: 0 };
const unserved = (field: string) => {
  const message = `Cannot query field "${field}" on type "Query".`;
  return new GraphQLRequestError(message, 200, [{ message }]);
};
let enabled: () => unknown;
let used: () => unknown;
beforeEach(() => {
  void i18n.changeLanguage('en');
  enabled = () => true;
  used = () => usage;
  gqlMock.mockReset();
  gqlMock.mockImplementation(async (_svc: string, doc: string) => {
    const d = String(doc);
    if (d.includes('query LiveAveragesEnabled')) return { liveAveragesEnabled: enabled() };
    if (d.includes('query LiveAverageUsage')) return { liveAverageUsage: used() };
    if (d.includes('query MetricDefinitions')) {
      return { metricDefinitions: { pagination: { totalRecords: 5 }, results: [
        metric('temp', 'DOUBLE'), metric('flow-rate', 'INTEGER'), metric('on', 'BOOLEAN'), metric('note', 'STRING'), metric('twice', 'DOUBLE', true),
      ] } };
    }
    return new Promise(() => {}); // the formula's own verdict is not this file's subject
  });
});

describe('the average form', () => {
  function Editor({ start }: { start: string }) {
    const [expression, setExpression] = useState(start);
    return <FormulaEditor profileToken="p" metricKey="mean" dataType="DOUBLE" minValue="" maxValue="" expression={expression} onChange={setExpression} />;
  }
  const formula = () => (screen.getByLabelText('Formula') as HTMLTextAreaElement).value;
  const insert = () => screen.getByRole('button', { name: 'Insert' }) as HTMLButtonElement;
  async function pick(key: string) {
    fireEvent.click(screen.getByRole('button', { name: 'Average over time…' }));
    fireEvent.click(await screen.findByLabelText('Measured metric'));
    fireEvent.click(await within(await screen.findByRole('dialog')).findByRole('button', { name: key }));
  }

  it('offers the measured numbers only, and inserts the call', async () => {
    render(<Editor start="" />);
    fireEvent.click(screen.getByRole('button', { name: 'Average over time…' }));
    expect(insert().disabled).toBe(true); // no metric yet
    fireEvent.click(await screen.findByLabelText('Measured metric'));
    const list = within(await screen.findByRole('dialog'));
    await list.findByRole('button', { name: 'temp' });
    expect(list.getAllByRole('button').map((o) => o.textContent)).toEqual(['temp', 'flow-rate']);
    fireEvent.click(list.getByRole('button', { name: 'flow-rate' }));
    fireEvent.click(insert());
    expect(formula()).toBe('window.avg(m["flow-rate"], "15m")');
    expect(screen.queryByTestId('average-form')).toBeNull();
  });

  it('says how often a device may report, and refuses a length out of range', async () => {
    render(<Editor start="" />);
    await pick('temp');
    expect(screen.getByText(/at most 1,024 readings.*every 1 s/)).toBeTruthy();
    fireEvent.change(screen.getByLabelText('Length'), { target: { value: '1440' } });
    expect(screen.getByText(/every 85 s/)).toBeTruthy();
    expect(insert().disabled).toBe(false);
    for (const bad of ['1441', '0', '1.5', '']) {
      fireEvent.change(screen.getByLabelText('Length'), { target: { value: bad } });
      expect(insert().disabled, bad).toBe(true);
    }
  });

  it('replaces the average a formula already has, since it may have only one', async () => {
    render(<Editor start={'temp - window.avg(m["a)b"], "1h")'} />);
    await pick('temp');
    fireEvent.click(insert());
    expect(formula()).toBe('temp - window.avg(temp, "15m")');
  });

  it('spells keys and places the call', () => {
    expect(averageCall('a"b', '1h')).toBe('window.avg(m["a\\"b"], "1h")');
    expect(withAverage('temp - X', 'C', 7, 8)).toBe('temp - C');
    expect(withAverage('window.avg(a, "1h")', '$&', 0, 0)).toBe('$&');
  });
});

describe('the notice on a formula with an average', () => {
  it('says that it cannot be published while averages are off', async () => {
    enabled = () => false;
    render(<AverageNotice />);
    expect(await screen.findByText(/cannot be published/)).toBeTruthy();
    expect(screen.queryByText(/Once the profile is published/)).toBeNull();
    expect(gqlMock.mock.calls.some(([, d]) => String(d).includes('LiveAverageUsage'))).toBe(false);
  });

  it('says what happens after publishing, and shows what the tenant uses', async () => {
    render(<AverageNotice />);
    expect(await screen.findByText(/Alarms use it at once/)).toBeTruthy();
    expect(screen.queryByText(/cannot be published/)).toBeNull();
    const line = (await screen.findByTestId('average-usage')).textContent;
    expect(line).toContain('1,200 readings in 3 windows');
    expect(line).toContain('262,144 readings and 32,768 windows in each processing partition');
    expect(line).not.toContain('left out');
  });

  it('counts the readings a limit left out', async () => {
    used = () => ({ ...usage, overLimit: 1500, noRoom: 1 });
    render(<AverageNotice />);
    expect(await screen.findByText(/1,501 readings were left out/)).toBeTruthy();
  });

  it('treats an older device-management as off', async () => {
    enabled = () => { throw unserved('liveAveragesEnabled'); };
    render(<AverageNotice />);
    expect(await screen.findByText(/cannot be published/)).toBeTruthy();
  });

  it('shows no usage from an older event-processing', async () => {
    used = () => { throw unserved('liveAverageUsage'); };
    render(<AverageNotice />);
    await screen.findByText(/Alarms use it at once/);
    await waitFor(() => expect(gqlMock.mock.calls.some(([, d]) => String(d).includes('LiveAverageUsage'))).toBe(true));
    expect(screen.queryByTestId('average-usage')).toBeNull();
  });

  it('claims neither when the answer failed', async () => {
    enabled = () => { throw new Error('offline'); };
    render(<AverageNotice />);
    await waitFor(() => expect(gqlMock).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.getByText(/no earlier readings/)).toBeTruthy();
    expect(screen.queryByText(/published/)).toBeNull();
  });
});
