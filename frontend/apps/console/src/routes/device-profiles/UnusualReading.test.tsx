// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The steps of "Unlike its own past" in the New detection rule drawer: offered only with live
// averages, two saves by the person through the ordinary forms, and a second save that fails is
// shown as failed with the first one still named.
import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => gqlMock(...args),
}));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: { authorities: [] }, isAuthenticated: true, isIdentityAuthenticated: true }) }));
vi.mock('@/lib/token-masks', () => ({ getTokenMasks: async () => ({}) }));

import { ToastProvider } from '@/components/ui/toast';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { DetectionRuleAuthoring } from './DetectionRuleAuthoring';
import { FormulaEditor } from './FormulaEditor';

type Vars = { request?: Record<string, unknown> };
const metric = (metricKey: string, dataType = 'DOUBLE', expression: string | null = null) => ({
  id: metricKey, token: metricKey, metricKey, dataType, unit: 'C', expression, calculated: expression != null, historyOnly: expression != null ? false : null,
});
let metrics: ReturnType<typeof metric>[];
let enabled: () => unknown;
let ruleSave: () => unknown;
const sent: { metric: Record<string, unknown>[]; rule: Record<string, unknown>[] } = { metric: [], rule: [] };
const done = vi.fn();

beforeEach(() => {
  void i18n.changeLanguage('en');
  metrics = [metric('temp'), metric('note', 'STRING')];
  enabled = () => true;
  ruleSave = () => ({ createDetectionRule: { id: '1', token: 'r' } });
  sent.metric = [];
  sent.rule = [];
  done.mockReset();
  gqlMock.mockReset();
  gqlMock.mockImplementation(async (_svc: string, doc: string, vars?: Vars) => {
    const d = String(doc);
    if (d.includes('query LiveAveragesEnabled')) return { liveAveragesEnabled: enabled() };
    if (d.includes('query MetricDefinitions')) return { metricDefinitions: { pagination: { totalRecords: metrics.length }, results: metrics } };
    if (d.includes('mutation CreateMetricDefinition')) {
      const request = vars!.request!;
      sent.metric.push(request);
      metrics = [...metrics, metric(request.metricKey as string, 'DOUBLE', request.expression as string)];
      return { createMetricDefinition: { id: '9', token: request.token } };
    }
    if (d.includes('mutation CreateDetectionRule')) {
      sent.rule.push(vars!.request!);
      return ruleSave();
    }
    return new Promise(() => {}); // verdicts, groups and the like are not this file's subject
  });
});
afterEach(cleanup);

const draw = () =>
  render(
    <MemoryRouter>
      <ToastProvider>
        <ConfirmProvider>
          <DetectionRuleAuthoring profileToken="p" onDone={done} />
        </ConfirmProvider>
      </ToastProvider>
    </MemoryRouter>,
  );

async function choose(label: string, option: RegExp | string) {
  fireEvent.click(await screen.findByLabelText(label));
  fireEvent.click(await within(await screen.findByRole('dialog')).findByRole('button', { name: option }));
}
const openPreset = async () => fireEvent.click(await screen.findByRole('button', { name: 'Unlike its own past (Preview)' }));
const distance = (value: string) => fireEvent.change(screen.getByLabelText(/^Distance that counts as unusual/), { target: { value } });
const button = (name: string | RegExp) => screen.getByRole('button', { name }) as HTMLButtonElement;

describe('whether the preset is offered', () => {
  it('is not while live averages are off, and says why', async () => {
    enabled = () => false;
    draw();
    expect((await screen.findByTestId('unusual-off')).textContent).toContain('operator has not turned on');
    expect(screen.queryByRole('button', { name: 'Unlike its own past (Preview)' })).toBeNull();
  });

  it('is not while the answer is unknown, and claims nothing', async () => {
    enabled = () => { throw new Error('offline'); };
    draw();
    await waitFor(() => expect(gqlMock).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByRole('button', { name: 'Unlike its own past (Preview)' })).toBeNull();
    expect(screen.queryByTestId('unusual-off')).toBeNull();
  });

  it('offers the whole formula for an empty one, only with live averages', async () => {
    const editor = (expression: string, dataType = 'DOUBLE') => (
      <FormulaEditor profileToken="p" metricKey="g" dataType={dataType} minValue="" maxValue="" expression={expression} onChange={() => {}} />
    );
    enabled = () => false;
    render(editor(''));
    await waitFor(() => expect(gqlMock).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByRole('button', { name: 'Distance from average…' })).toBeNull();
    cleanup();
    enabled = () => true;
    render(editor(''));
    expect(await screen.findByRole('button', { name: 'Distance from average…' })).toBeTruthy();
    cleanup();
    for (const other of [editor('temp'), editor('', 'INTEGER')]) {
      render(other);
      await new Promise((r) => setTimeout(r, 0));
      expect(screen.queryByRole('button', { name: 'Distance from average…' })).toBeNull();
      cleanup();
    }
  });

  it('writes the whole formula from the formula editor', async () => {
    const onChange = vi.fn();
    render(<FormulaEditor profileToken="p" metricKey="g" dataType="DOUBLE" minValue="" maxValue="" expression="" onChange={onChange} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Distance from average…' }));
    await choose('Measured metric', 'temp');
    fireEvent.click(button('Insert'));
    expect(onChange).toHaveBeenCalledWith('math.abs(double(m["temp"]) - window.avg(m["temp"], "15m"))');
  });
});

describe('the two steps', () => {
  async function toMetricStep() {
    draw();
    await openPreset();
    expect(button('Continue').disabled).toBe(true);
    await choose('Measured metric', 'temp');
    expect(button('Continue').disabled).toBe(true); // no distance yet
    distance('0');
    expect(button('Continue').disabled).toBe(true);
    distance('5');
    fireEvent.click(button('Continue'));
  }

  it('fills the metric form, then the rule form, and saves only what the person saves', async () => {
    await toMetricStep();
    const key = await screen.findByLabelText('Metric key');
    expect((key as HTMLInputElement).value).toBe('temp_gap');
    expect((screen.getByLabelText('Formula') as HTMLTextAreaElement).value).toBe(
      'math.abs(double(m["temp"]) - window.avg(m["temp"], "15m"))',
    );
    expect(sent.metric).toHaveLength(0);
    // The person can change it before saving, and the rule follows what was saved.
    fireEvent.change(key, { target: { value: 'temp_far' } });
    await waitFor(() => expect(button('Create metric').disabled).toBe(false));
    fireEvent.click(button('Create metric'));
    expect((await screen.findByTestId('unusual-saved')).textContent).toContain('temp_far is saved');
    expect(sent.metric).toHaveLength(1);
    expect(sent.metric[0]).toMatchObject({ metricKey: 'temp_far', dataType: 'DOUBLE', unit: 'C' });
    expect(sent.rule).toHaveLength(0);
    await waitFor(() => expect(button('Create detection rule').disabled).toBe(false));
    fireEvent.click(button('Create detection rule'));
    await waitFor(() => expect(done).toHaveBeenCalled());
    const saved = JSON.parse(sent.rule[0].definition as string);
    expect(saved.when).toEqual({ metric: 'temp_far', op: 'gt', threshold: 5 });
    expect(saved.severity).toBe('warning');
    expect(saved.actions).toEqual([{ type: 'raiseAlarm', raiseAlarm: { alarmKey: 'unusual-temp' } }]);
  });

  it('says what exists when the rule cannot be saved, and does not report success', async () => {
    ruleSave = () => { throw new Error('the broker is away'); };
    await toMetricStep();
    await waitFor(() => expect(button('Create metric').disabled).toBe(false));
    fireEvent.click(button('Create metric'));
    await screen.findByTestId('unusual-saved');
    await waitFor(() => expect(button('Create detection rule').disabled).toBe(false));
    fireEvent.click(button('Create detection rule'));
    expect(await screen.findByText(/the broker is away/)).toBeTruthy();
    expect(done).not.toHaveBeenCalled();
    expect(await screen.findByText(/The rule was not saved\. The calculated metric temp_gap is saved/)).toBeTruthy();
    expect(screen.getByTestId('unusual-saved').textContent).toContain('temp_gap is saved');
    expect(screen.getByTestId('unusual-saved').textContent).toContain('The rule is not saved until you create it');
    // And the person goes on from there.
    ruleSave = () => ({ createDetectionRule: { id: '1', token: 'r' } });
    await waitFor(() => expect(button('Create detection rule').disabled).toBe(false));
    fireEvent.click(button('Create detection rule'));
    await waitFor(() => expect(done).toHaveBeenCalled());
    expect(sent.metric).toHaveLength(1);
  });

  it('offers a saved distance metric again, to be chosen, and makes no second one', async () => {
    metrics = [metric('temp'), metric('temp_gap', 'DOUBLE', 'math.abs(temp - window.avg(temp, "1h"))')];
    draw();
    await openPreset();
    await screen.findByLabelText('Distance metric');
    distance('5');
    expect(button('Continue').disabled).toBe(true); // nothing is picked for the person
    await choose('Distance metric', /temp_gap/);
    fireEvent.click(button('Continue'));
    expect((await screen.findByTestId('unusual-saved')).textContent).toContain('uses the saved calculated metric temp_gap');
    expect(sent.metric).toHaveLength(0);
  });
});
