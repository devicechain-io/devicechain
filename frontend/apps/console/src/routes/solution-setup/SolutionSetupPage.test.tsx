// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The page end to end around the real form, dashboard builder and saved setup. Faked: the service
// calls, and the board's drawing (its definition is checked in recipe.test.ts).
import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({
  authorities: ['*'], absent: '', draft: vi.fn(), compile: vi.fn(), stage: vi.fn(), profile: vi.fn(), type: vi.fn(), get: vi.fn(), create: vi.fn(),
}));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { tenant: 'acme', username: 'ann', authorities: h.authorities } }),
}));
vi.mock('@/lib/api/solution-setup', async (original) => ({
  ...(await original<typeof import('@/lib/api/solution-setup')>()), compileSolution: h.compile, draftSolutionFromText: h.draft,
}));
vi.mock('@/lib/capabilities', async (original) => ({
  ...(await original<typeof import('@/lib/capabilities')>()),
  useFunctionalAreaStatus: (area: string) => (area === h.absent ? 'absent' : 'present'),
}));
vi.mock('@/lib/api/device-management', () => ({ getDeviceProfile: h.profile, getDeviceType: h.type }));
vi.mock('@/lib/api/solution-devices', async (original) => ({
  ...(await original<typeof import('@/lib/api/solution-devices')>()),
  stageSolutionDevices: h.stage,
}));
vi.mock('@/lib/api/dashboards', () => ({ getDashboard: h.get, createDashboard: h.create }));
vi.mock('@devicechain/widgets', async (original) => ({
  ...(await original<typeof import('@devicechain/widgets')>()), DashboardRenderer: () => <div>board preview</div>,
}));
vi.mock('@/components/ui/token-field', () => ({
  TokenField: (p: { value: string; onChange: (v: string) => void }) => (
    <input aria-label="ID" value={p.value} onChange={(e) => p.onChange(e.target.value)} />
  ),
}));

import { GraphQLRequestError } from '@devicechain/client';
import SolutionSetupPage from './SolutionSetupPage';

const page = () => render(<MemoryRouter><SolutionSetupPage /></MemoryRouter>);
const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }));
const bundle = '{"version":1,"profile":{"token":"cold-1"}}';
const checks = [{ alarmKey: 'too-warm', expect: 'RAISES', value: 8.1, seconds: 600, passed: true }];

beforeEach(() => {
  vi.resetAllMocks();
  window.localStorage.clear();
  h.authorities = ['*'];
  h.absent = '';
  h.compile.mockResolvedValue({ deviceBundleJson: bundle, checks, diagnostics: [] });
  for (const read of [h.profile, h.type, h.get]) read.mockResolvedValue(null);
});
afterEach(cleanup);

async function toReview() {
  page();
  press('Cold room');
  fireEvent.change(screen.getByLabelText('ID'), { target: { value: 'cold-1' } });
  press('Test and review');
  await screen.findByRole('button', { name: 'Approve and create' });
}

describe('setting up a solution', () => {
  it('creates nothing before approval, then exactly what was shown', async () => {
    await toReview();
    expect(JSON.parse(h.compile.mock.calls[0][0])).toMatchObject({ token: 'cold-1', dashboard: 'overview' });
    expect(screen.getByText('8.1 °C for 10 minutes: alarm raised')).toBeTruthy();
    expect(screen.getByText('board preview')).toBeTruthy();
    expect(h.stage).not.toHaveBeenCalled();
    expect(h.create).not.toHaveBeenCalled();

    press('Approve and create');
    await screen.findByText('Cold room is ready as a draft');
    expect(h.stage).toHaveBeenCalledWith(expect.any(String), bundle, { ownsSession: expect.any(Function) });
    expect(h.create).toHaveBeenCalledWith(expect.objectContaining({ token: 'cold-1', name: 'Cold room' }), { ownsSession: expect.any(Function) });
    expect(screen.getByRole('link', { name: /Publish the device profile/ }).getAttribute('href')).toBe('/device-profiles/cold-1');
  });

  it('finishes after a reload what was cut short, under the same request', async () => {
    h.create.mockRejectedValueOnce(new Error('connection lost'));
    await toReview();
    press('Approve and create');
    await screen.findByText('connection lost');
    cleanup();
    page();
    expect(screen.getByText(/of Cold room are created. The dashboard is not confirmed yet/)).toBeTruthy();
    press('Finish creating');
    await screen.findByText('Cold room is ready as a draft');
    expect(h.stage).toHaveBeenCalledTimes(2);
    expect(h.stage.mock.calls[0].slice(0, 2)).toEqual(h.stage.mock.calls[1].slice(0, 2));
    expect(h.create.mock.calls[0][0]).toEqual(h.create.mock.calls[1][0]);
  });

  it('goes back to the form when the ID was taken after the review', async () => {
    h.stage.mockRejectedValueOnce(new GraphQLRequestError('taken', 200, [{ message: 'taken', extensions: { code: 'CONFLICT' } }]));
    await toReview();
    h.type.mockResolvedValue({ token: 'cold-1' });
    press('Approve and create');
    expect(await screen.findByText(/cold-1 is already used by .* Choose another ID/)).toBeTruthy();
    expect(screen.getByLabelText('ID')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Finish creating' })).toBeNull();
    expect(window.localStorage.getItem('dc.solution.setup:acme:ann')).not.toContain('approved');
    expect(h.create).not.toHaveBeenCalled();
  });

  it('stops in plain words when what it created was replaced before it was finished', async () => {
    h.create.mockRejectedValueOnce(new Error('connection lost'));
    await toReview();
    press('Approve and create');
    await screen.findByText('connection lost');
    h.stage.mockRejectedValueOnce(new GraphQLRequestError('removed', 200, [{ message: 'removed', extensions: { code: 'CONFLICT' } }]));
    h.type.mockResolvedValue({ token: 'cold-1' });
    press('Finish creating');
    expect(await screen.findByText(/What now has the ID cold-1 is not what this setup created/)).toBeTruthy();
    expect(h.create).toHaveBeenCalledTimes(1);
    expect(screen.queryByText(/· Created/)).toBeNull();
    press('Go back and change it');
    expect(screen.getByDisplayValue('cold-1')).toBeTruthy();
  });

  it('brings the review and what must be fixed into view, and leaves typing alone', async () => {
    const seen = vi.fn();
    Element.prototype.scrollIntoView = seen;
    h.compile.mockResolvedValueOnce({ deviceBundleJson: null, checks: [], diagnostics: [{ path: 'alarms[1].threshold', code: 'REQUIRED' }] });
    page();
    press('Cold room');
    // The page scrolls in an effect, which can run just after the text it belongs to is on screen.
    const scrolled = (times: number) => waitFor(() => expect(seen).toHaveBeenCalledTimes(times));
    await scrolled(1);
    seen.mockClear();
    press('Test and review');
    await screen.findByRole('alert');
    await scrolled(1);
    fireEvent.change(screen.getByLabelText('ID'), { target: { value: 'cold-1' } });
    fireEvent.change(screen.getByLabelText('ID'), { target: { value: 'cold-2' } });
    expect(seen).toHaveBeenCalledTimes(1);
    press('Test and review');
    await screen.findByRole('button', { name: 'Approve and create' });
    await scrolled(2);
  });

  it.each(['while it was compiled', 'while the ID was checked'])('drops a plan whose recipe was edited %s', async (when) => {
    let answer = () => {};
    const late = (value: unknown) => new Promise((resolve) => { answer = () => resolve(value); });
    if (when === 'while it was compiled') h.compile.mockReturnValueOnce(late({ deviceBundleJson: bundle, checks, diagnostics: [] }));
    else h.type.mockReturnValueOnce(late(null));
    page();
    press('Cold room');
    press('Test and review');
    await waitFor(() => expect(when === 'while it was compiled' ? h.compile : h.type).toHaveBeenCalled());
    press('Remove alarm 1');
    await act(async () => answer());
    await waitFor(() => expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Test and review' }).disabled).toBe(false));
    expect(screen.queryByRole('button', { name: 'Approve and create' })).toBeNull();
    press('Test and review');
    await screen.findByRole('button', { name: 'Approve and create' });
    expect(JSON.parse(h.compile.mock.calls[1][0]).alarms).toHaveLength(1);
  });

  it('never overwrites the record of a creation in progress in another tab', async () => {
    page();
    press('Cold room');
    const other = JSON.stringify({ recipe: { version: 1, name: 'Other', metrics: [], alarms: [] },
      approved: { requestId: 'r-1', deviceBundleJson: bundle, devicesDone: true, dashboard: { token: 'other', name: 'Other', description: '', definition: '{}' } } });
    window.localStorage.setItem('dc.solution.setup:acme:ann', other);
    fireEvent.change(screen.getByLabelText('ID'), { target: { value: 'cold-2' } });
    expect(screen.getByDisplayValue('cold-2')).toBeTruthy();
    press('Start over');
    expect(window.localStorage.getItem('dc.solution.setup:acme:ann')).toBe(other);
    cleanup();
    page();
    press('Keep what exists and stop'); // The tab that shows the creation may end it.
    expect(window.localStorage.getItem('dc.solution.setup:acme:ann')).toBeNull();
  });

  it('shows the exact limit that is stored', async () => {
    h.compile.mockResolvedValue({ deviceBundleJson: bundle, checks: [{ ...checks[0], value: 0.00044 }], diagnostics: [] });
    page();
    press('Cold room');
    fireEvent.change(screen.getAllByLabelText(/^Limit/)[0], { target: { value: '0.0004' } });
    press('Test and review');
    expect(await screen.findByText(/Temperature above 0\.0004\s°C/)).toBeTruthy();
    expect(screen.getByText(/^0\.00044\s°C for 10 minutes: alarm raised/)).toBeTruthy();
  });

  it('refuses to create when an alarm failed its test', async () => {
    h.compile.mockResolvedValue({ deviceBundleJson: bundle, checks: [{ ...checks[0], passed: false }], diagnostics: [] });
    await toReview();
    press('Approve and create');
    expect(h.stage).not.toHaveBeenCalled();
  });

  it('names the field a refused recipe must change', async () => {
    h.compile.mockResolvedValue({ deviceBundleJson: null, checks: [], diagnostics: [{ path: 'alarms[1].threshold', code: 'REQUIRED' }] });
    page();
    press('Cold room');
    press('Test and review');
    expect((await screen.findByRole('alert')).textContent).toContain('Alarm 2 · Limit: Fill this in.');
  });

  it('stops before approval when the ID is taken', async () => {
    h.type.mockResolvedValue({ token: 'cold-1' });
    page();
    press('Cold room');
    fireEvent.change(screen.getByLabelText('ID'), { target: { value: 'cold-1' } });
    press('Test and review');
    await screen.findByText(/cold-1 is already used/);
    expect(screen.queryByRole('button', { name: 'Approve and create' })).toBeNull();
  });

  it('says so while a service is still the previous release', async () => {
    const message = 'Cannot query field "compileSolution" on type "Query".';
    h.compile.mockRejectedValue(new GraphQLRequestError(message, 200, [{ message }]));
    page();
    press('Cold room');
    press('Test and review');
    await waitFor(() => expect(screen.getByText(/still being upgraded/)).toBeTruthy());
  });

  it('is not offered without both write permissions', () => {
    h.authorities = ['device:write'];
    page();
    expect(screen.getByText(/You need permission/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Cold room' })).toBeNull();
  });
});

describe('describing a solution', () => {
  const answer = (over: object) => ({ status: 'DRAFTED', recipeJson: null, question: null, diagnostics: [], ...over });
  const recipeJson = JSON.stringify({
    version: 1, token: '', name: 'Freezers', dashboard: 'overview',
    metrics: [{ key: 'temperature', name: 'Temperature', dataType: 'DOUBLE', unit: '°C' }],
    alarms: [{ key: 'warm', name: 'Warm', metric: 'temperature', op: 'gt', threshold: -15, forSeconds: 600, severity: 'critical' }],
  });
  const describeIt = (text: string) => {
    page();
    fireEvent.change(screen.getByLabelText(/What do the devices measure/), { target: { value: text } });
    press('Draft with AI');
  };

  it('puts the draft in the form, and creates nothing without the same test and approval', async () => {
    h.draft.mockResolvedValue(answer({ recipeJson }));
    describeIt('  freezers, critical above -15 for 10 minutes ');
    await screen.findByText(/AI drafted this/);
    expect(h.draft).toHaveBeenCalledExactlyOnceWith('freezers, critical above -15 for 10 minutes');
    expect(screen.getByDisplayValue('Freezers')).toBeTruthy();
    expect(h.compile).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText('ID'), { target: { value: 'freezers' } });
    press('Test and review');
    await screen.findByRole('button', { name: 'Approve and create' });
    expect(JSON.parse(h.compile.mock.calls[0][0])).toEqual({ ...JSON.parse(recipeJson), token: 'freezers' });
    expect(h.stage).not.toHaveBeenCalled();
  });

  it('asks for what is missing and keeps the text', async () => {
    h.draft.mockResolvedValue(answer({
      status: 'NEEDS_DETAIL', question: 'How warm?', diagnostics: [{ path: 'alarms[0].threshold', code: 'UNSTATED_LIMIT' }],
    }));
    describeIt('warn me when it is warm');
    await screen.findByText('The model asks: How warm?');
    expect(screen.getByText(/does not say at which value/)).toBeTruthy();
    expect(screen.getByDisplayValue('warn me when it is warm')).toBeTruthy();
  });

  it.each([
    ['REJECTED', /No usable draft/], ['RATE_LIMITED', /used its AI requests/],
    ['TIMED_OUT', /did not answer in time/], ['UNAVAILABLE', /not available for this tenant/],
    ['BUSY', /is busy or could not answer/], ['MISCONFIGURED', /key is missing/],
    ['CUT_OFF', /was cut off/], ['REFUSED', /declined this description/],
  ])('explains %s and still offers the templates', async (status, message) => {
    h.draft.mockResolvedValue(answer({ status, diagnostics: [{ path: 'metrics[0].key', code: 'INVALID_KEY' }] }));
    describeIt('freezers');
    await screen.findByText(message);
    expect(screen.queryByText('Fix these first')).toBeNull();
    expect(screen.getByRole('button', { name: 'Cold room' })).toBeTruthy();
  });

  it('does not replace a template chosen while the draft was on its way', async () => {
    let arrive = (_: unknown) => {};
    h.draft.mockReturnValue(new Promise((resolve) => { arrive = resolve; }));
    describeIt('freezers');
    press('Cold room');
    await act(async () => arrive(answer({ recipeJson })));
    expect(screen.getByDisplayValue('Cold room')).toBeTruthy();
    expect(screen.queryByText(/AI drafted this/)).toBeNull();
  });

  it('refuses more text than the service takes, counted in bytes', () => {
    page();
    fireEvent.change(screen.getByLabelText(/What do the devices measure/), { target: { value: '温'.repeat(401) } });
    expect(screen.getByText('This is too long. Shorten the description.')).toBeTruthy();
    press('Draft with AI');
    expect(h.draft).not.toHaveBeenCalled();
  });

  it('is not offered where AI is not installed', () => {
    h.absent = 'ai-inference';
    page();
    expect(screen.getByRole('button', { name: 'Cold room' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Draft with AI' })).toBeNull();
  });
});
