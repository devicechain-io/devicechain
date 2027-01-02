// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { ToastProvider } from '@/components/ui/toast';
import { DECLARATION } from '@/routes/outcome-intents/fixtures';

const h = vi.hoisted(() => ({ gql: vi.fn(), claims: {} as Record<string, unknown> }));
vi.mock('@devicechain/client', async importOriginal => ({ ...await importOriginal<typeof import('@devicechain/client')>(), gql: h.gql }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims }) }));
import { OutcomeLimitsPanel } from './OutcomeLimitsPanel';
import { sameLimits } from './model';

const member = (change: object = {}) => ({ typ: 'access', tenant: 'acme', username: 'ann', authorities: ['device:read', 'device:write'], scopeAnchors: [], ...change });
const metric = (metricKey: string, change: object = {}) => ({ id: metricKey, token: metricKey, metricKey, name: null, dataType: 'DOUBLE', unit: '°C', calculated: false, ...change });
const DRAFT = JSON.stringify((({ profileVersion: _, ...rest }) => rest)(JSON.parse(DECLARATION)));
let profile: Record<string, unknown>;
let metrics: object[];
let write: (variables: Record<string, string>) => unknown;
const sent = (operation: string) => h.gql.mock.calls.filter(([, document]) => String(document).includes(operation));

beforeEach(() => {
  vi.resetAllMocks(); h.claims = member();
  profile = { token: 'air-handler', outcome: DRAFT, configurationDeclaration: [{ key: 'supply-setpoint', valueType: 'LONG' }], activeProfileVersion: { version: 3, outcome: DECLARATION } };
  metrics = [metric('room-temperature'), metric('supply-setpoint-actual')];
  write = ({ declaration }) => ({ setDeviceProfileOutcome: { outcome: declaration } });
  h.gql.mockImplementation(async (_area: string, document: unknown, variables: Record<string, string>) => {
    const text = String(document);
    if (text.includes('query ProfileOutcome')) return { deviceProfilesByToken: [profile] };
    if (text.includes('query MetricDefinitions')) return { metricDefinitions: { results: metrics, pagination: { totalRecords: metrics.length } } };
    if (text.includes('mutation SetDeviceProfileOutcome')) return write(variables);
    if (text.includes('mutation ClearDeviceProfileOutcome')) return { clearDeviceProfileOutcome: { outcome: null } };
    throw new Error(`unanswered operation: ${text.slice(0, 60)}`);
  });
});
afterEach(cleanup);
const show = () => render(<ToastProvider><ConfirmProvider><OutcomeLimitsPanel profileToken="air-handler" activeVersion={3} /></ConfirmProvider></ToastProvider>);
const button = (name: string) => screen.findByRole<HTMLButtonElement>('button', { name });
const type = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });

describe('outcome limits of a profile', () => {
  it('says that declaring allows nothing to act, and how the draft stands', async () => {
    show();
    await screen.findByText('Same as version 3');
    screen.getByText(/Declaring it allows nothing to act/);
    expect((await button('Save to the draft')).disabled).toBe(true);
  });

  it('saves the edited limits as whole numbers', async () => {
    show();
    await screen.findByText('Same as version 3');
    type('Highest reading to accept (°C)', '45.5');
    fireEvent.click(await button('Save to the draft'));
    await screen.findByText('Draft, not published yet');
    const [variables] = sent('mutation SetDeviceProfileOutcome').map(call => call[2] as { token: string; declaration: string });
    expect(variables.token).toBe('air-handler');
    expect(sameLimits(variables.declaration, JSON.stringify({ ...JSON.parse(DRAFT), plausibleMax: 455 }))).toBe(true);
  });

  it('marks a wrong field and saves nothing', async () => {
    show();
    await screen.findByText('Same as version 3');
    type('Changes in 24 hours, at most', '9');
    fireEvent.click(await button('Save to the draft'));
    await screen.findByText(/Correct the marked fields/);
    screen.getByText('This is outside what is allowed here.');
    expect(sent('mutation SetDeviceProfileOutcome')).toHaveLength(0);
  });

  it('shows what the server refuses and keeps what was typed', async () => {
    write = () => { throw new GraphQLRequestError('configKey "supply-setpoint" must be declared as LONG', 200, [{ message: 'configKey' }]); };
    show();
    await screen.findByText('Same as version 3');
    type('One change (°C)', '2');
    fireEvent.click(await button('Save to the draft'));
    await screen.findByText(/must be declared as LONG/);
    expect(screen.getByLabelText<HTMLInputElement>('One change (°C)').value).toBe('2');
  });

  it('clears the draft after asking, and says the version still has them', async () => {
    show();
    fireEvent.click(await button('Clear'));
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Clear' }));
    await screen.findByText('Cleared in the draft, version 3 still has them');
    expect(sent('mutation ClearDeviceProfileOutcome')[0][2]).toEqual({ token: 'air-handler' });
  });

  it('says what the profile lacks before limits can be declared', async () => {
    profile = { ...profile, outcome: null, activeProfileVersion: null };
    metrics = [metric('room-temperature'), metric('average', { calculated: true }), metric('mode', { dataType: 'STRING' }), metric('count', { unit: null })];
    show();
    await screen.findByText(/needs two number metrics/);
  });

  it.each([['without device:write', { authorities: ['device:read'] }], ['limited to a customer', { scopeAnchors: ['customer:north'] }]])('is read-only for a member %s', async (_, change) => {
    h.claims = member(change);
    show();
    await screen.findByText(/You can read these limits/);
    expect(screen.queryByRole('button', { name: 'Save to the draft' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Clear' })).toBeNull();
    expect(screen.getByRole<HTMLFieldSetElement>('group', { name: 'Limits for outcome intents' }).disabled).toBe(true);
  });

  it('shows limits it cannot edit as they are stored', async () => {
    profile = { ...profile, outcome: DRAFT.replace('"scale":10,"plausibleMin"', '"scale":3,"plausibleMin"') };
    show();
    await screen.findByText(/cannot show these limits as a form/);
    expect(screen.queryByRole('button', { name: 'Save to the draft' })).toBeNull();
  });

  it('never calls limits undeclared while the previous release answers', async () => {
    h.gql.mockImplementation(async (_area: string, document: unknown) => {
      if (String(document).includes('query ProfileOutcome')) { const message = 'Cannot query field "outcome" on type "DeviceProfile".'; throw new GraphQLRequestError(message, 200, [{ message }]); }
      return { metricDefinitions: { results: [], pagination: { totalRecords: 0 } } };
    });
    show();
    await waitFor(() => screen.getByText(/upgrade/));
    expect(screen.queryByText('Not declared')).toBeNull();
  });

  it('shows the limits read only once the switch of the instance is known to be off', async () => {
    write = () => { throw new GraphQLRequestError('off', 200, [{ message: 'off', extensions: { code: 'FEATURE_SWITCHED_OFF' } }]); };
    show();
    await screen.findByText('Same as version 3');
    type('One change (°C)', '2');
    fireEvent.click(await button('Save to the draft'));
    await screen.findByText(/can be read but not changed/);
    expect(screen.queryByRole('button', { name: 'Save to the draft' })).toBeNull();
  });
});
