// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';

const h = vi.hoisted(() => ({ gql: vi.fn(), authorities: [] as string[], superuser: false }));
vi.mock('@devicechain/client', async importOriginal => ({ ...await importOriginal<typeof import('@devicechain/client')>(), gql: h.gql }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({
  claims: { typ: 'access', tenant: 'acme', username: 'cat@example.com', authorities: h.authorities, scopeAnchors: [], actingAsSuperuser: h.superuser },
  identityToken: 'session', logout: vi.fn(), stepUp: vi.fn(),
}) }));
import { active, approved, DIGEST, minutes, publication, run, SPEC, TERMS, trial } from './fixtures';
import type { OutcomeDeliveryStatus } from '@/gql/outcome-runs/graphql';
import OutcomeIntentPage from './OutcomeIntentPage';
import OutcomeIntentsPage from './OutcomeIntentsPage';

const ALL = ['intent:read', 'intent:write', 'intent:actuation-policy', 'device:read', 'device:write', 'fleet:operate'];
type Handler = (variables: Record<string, unknown>) => unknown;
let answers: Record<string, Handler>;
const refuse = (message: string, code?: string) => () => { throw new GraphQLRequestError(message, 200, [{ message, ...code && { extensions: { code } } }]); };
const sent = (operation: string) => h.gql.mock.calls.filter(([, document]) => String(document).includes(operation));
const rows = (...list: unknown[]) => () => ({ outcomeIntents: { rows: list, nextCursor: null } });
const runs = (...list: ReturnType<typeof run>[]) => () => ({ outcomeExecutions: { rows: list, nextCursor: null } });
const targets = (...list: object[]) => () => ({ outcomeStopTargets: { rows: list, nextCursor: null } });
const target = { token: 'room-201-comfort', version: 3, reviewDigest: DIGEST };

beforeEach(() => {
  vi.resetAllMocks(); h.authorities = ALL; h.superuser = false;
  answers = {
    'query OutcomeIntents(': rows(publication()),
    'query OutcomeExecutions(': runs(),
    'query OutcomeStopTargets(': targets(),
    'query CheckOutcomeIntent(': refuse('invalid spec', 'INVALID_SPEC'),
    'query OutcomeReviewPolicy ': () => ({ intentActuationPolicy: { enabled: true } }),
    'mutation StopOutcomeExecution(': () => ({ stopOutcomeExecution: true }),
    'mutation RequestOutcomeReview(': () => ({ requestIntentActivation: { digest: 'outcome:x', state: 'REQUESTED' } }),
    'mutation PrepareOutcomeExecution(': () => ({ prepareIntentExecution: { state: 'OFFERED', termsDigest: TERMS } }),
    'mutation RetireOutcomeIntent(': () => ({ retireOutcomeIntent: true }),
  };
  h.gql.mockImplementation(async (_area: string, document: unknown, variables: Record<string, unknown>) => {
    const text = `${String(document).trim()} `;
    const match = Object.keys(answers).find(key => text.includes(key));
    if (!match) throw new Error(`unanswered operation: ${text.slice(0, 80)}`);
    return answers[match](variables);
  });
});
afterEach(cleanup);
const show = (path = '/outcome-intents/room-201-comfort') => render(<MemoryRouter initialEntries={[path]}><ConfirmProvider><Routes>
  <Route path="outcome-intents" element={<OutcomeIntentsPage />} />
  <Route path="outcome-intents/:token" element={<OutcomeIntentPage />} />
</Routes></ConfirmProvider></MemoryRouter>);
const button = (name: string | RegExp) => screen.findByRole<HTMLButtonElement>('button', { name });
const confirmWith = async (name: string) => fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name }));

describe('Stop', () => {
  it('is offered with only device:write', async () => {
    h.authorities = ['device:write'];
    answers['query OutcomeStopTargets('] = targets(target);
    show('/outcome-intents');
    fireEvent.click(await button('Stop room-201-comfort, version 3'));
    expect((await screen.findByRole('dialog')).textContent).toContain('may still arrive at the device');
    await confirmWith('Stop');
    await screen.findByText(/A setting already sent may still arrive/);
    expect(sent('mutation StopOutcomeExecution(')[0][2]).toEqual({ reviewDigest: DIGEST });
    // Nothing this person may not read was asked for.
    expect(sent('query OutcomeIntents(')).toHaveLength(0);
    expect(sent('query OutcomeExecutions(')).toHaveLength(0);
  });

  it('works while the automation service does not answer', async () => {
    answers['query OutcomeIntents('] = refuse('down');
    answers['query OutcomeStopTargets('] = targets(target);
    show('/outcome-intents');
    await button('Stop room-201-comfort, version 3');
    await screen.findByText('down');
    expect(screen.queryByText('No outcome intent has been published yet.')).toBeNull();
  });

  it('never calls an unread list empty, and still offers a run it knows of', async () => {
    answers['query OutcomeStopTargets('] = refuse('no answer');
    answers['query OutcomeExecutions('] = runs(active());
    show('/outcome-intents');
    await screen.findByText(/something may be running. no answer/);
    await button('Stop room-201-comfort, version 3');
    expect(screen.queryByText('Nothing is started.')).toBeNull();
  });

  it('says it is not known when Stop got no answer', async () => {
    answers['query OutcomeStopTargets('] = targets(target);
    answers['mutation StopOutcomeExecution('] = refuse('timeout');
    show('/outcome-intents');
    fireEvent.click(await button(/^Stop room/));
    await confirmWith('Stop');
    await screen.findByText(/It is not known whether .* was stopped/);
    expect(screen.queryByText(/No further change is sent\./)).toBeNull();
    expect((await button(/^Stop room/)).disabled).toBe(false);
  });
});

describe('the list', () => {
  it('shows where each version stands, from one read of the runs', async () => {
    answers['query OutcomeIntents('] = rows(publication(), publication({ version: 2, retired: true, trial: null }), publication({ token: 'lab', evidenceDigest: 'outcome:x' }));
    answers['query OutcomeExecutions('] = runs(active());
    answers['query OutcomeStopTargets('] = targets(target);
    show('/outcome-intents');
    const table = await screen.findByRole('table');
    await within(table).findByText('May change the setting');
    within(table).getByText('Retired'); within(table).getByText('Trial complete');
    expect(within(table).getAllByText(/20.5 to 22.5 °C/)).toHaveLength(3);
    expect(sent('query OutcomeExecutions(')).toHaveLength(1);
  });
  it('says it is not known what runs when the device service does not answer', async () => {
    answers['query OutcomeExecutions('] = refuse('no answer');
    show('/outcome-intents');
    await within(await screen.findByRole('table')).findByText('Not known if it runs');
  });
  it.each([['does not answer', refuse('no answer')], ['answers only in part', () => ({ outcomeExecutions: { rows: [], nextCursor: 'more' } })]])(
    'never says that nothing started when the device service %s', async (_, answer) => {
      answers['query OutcomeIntents('] = rows(publication({ approval: approved(), reviewedEvidence: trial() }));
      answers['query OutcomeExecutions('] = answer;
      show('/outcome-intents');
      await within(await screen.findByRole('table')).findByText('Not known if it runs');
      expect(screen.queryByText('Approved, not started')).toBeNull();
    });
  it('says so when the previous release still answers', async () => {
    answers['query OutcomeIntents('] = refuse('Cannot query field "outcomeIntents" on type "Query".');
    answers['query OutcomeStopTargets('] = refuse('Cannot query field "outcomeStopTargets" on type "Query".');
    answers['query OutcomeExecutions('] = refuse('Cannot query field "outcomeExecutions" on type "Query".');
    show('/outcome-intents');
    expect((await screen.findAllByText(/upgrade/)).length).toBeGreaterThan(0);
    expect(screen.queryByText('No outcome intent has been published yet.')).toBeNull();
  });
  it('explains to a superuser why creating is not offered, and shows the rest', async () => {
    h.superuser = true;
    show('/outcome-intents');
    await screen.findByText(/takes the personal session of a member/);
    await screen.findByRole('table');
    expect(screen.queryByRole('link', { name: 'New outcome intent' })).toBeNull();
  });
});

describe('one outcome intent', () => {
  it('retires exactly the version it shows', async () => {
    show();
    const retire = await button('Retire');
    await waitFor(() => expect(retire.disabled).toBe(false));
    fireEvent.click(retire); await confirmWith('Retire');
    await waitFor(() => expect(sent('mutation RetireOutcomeIntent(')[0]?.[2]).toEqual({ token: 'room-201-comfort', version: 3 }));
  });

  it('does not go back to an older answer while it asks again after a failure', async () => {
    answers['query OutcomeIntents('] = rows(publication({ approval: approved(), reviewedEvidence: trial() }));
    show();
    await screen.findByText('Approved, not started');
    answers['query OutcomeExecutions('] = refuse('no answer');
    fireEvent.click(await button('Refresh'));
    await screen.findByText(/It is not known whether this version is started/);
    answers['query OutcomeExecutions('] = () => new Promise(() => {});
    await waitFor(async () => expect((await button('Refresh')).disabled).toBe(false));
    fireEvent.click(await button('Refresh'));
    await waitFor(() => expect(sent('query OutcomeExecutions(')).toHaveLength(3));
    expect(screen.queryByText('Approved, not started')).toBeNull();
    screen.getByText(/It is not known whether this version is started/);
  });

  it('shows the state of a replaced run until it ended', async () => {
    answers['query OutcomeIntents('] = rows(publication({ version: 4 }), publication({ retired: true, trial: null }));
    answers['query OutcomeExecutions('] = runs(active());
    show();
    const notice = (await screen.findByText(/Version 3 was replaced, but it is still started/)).parentElement!;
    within(notice).getByText('May change the setting');
    cleanup();
    answers['query OutcomeExecutions('] = runs(active({ state: 'CLOSED', stoppedAt: minutes(-1) }));
    show();
    await screen.findByText(/A trial changes nothing on the device/);
    expect(screen.queryByText(/still started/)).toBeNull();
  });

  it('shows every part of a time limit and a very small one exactly', async () => {
    answers['query OutcomeIntents('] = rows(publication({ spec: SPEC.replace('"minIntervalSeconds":1800', '"minIntervalSeconds":90061')
      .replace('"scale":10', '"scale":2000000000000000000').replace('"minProgress":2', '"minProgress":1') }));
    show();
    await screen.findByText('1 day 1 hour 1 minute 1 second');
    screen.getByText(/^1\/2,000,000,000,000,000,000 °C within/);
  });

  it('reads a version older than the newest 100 by itself', async () => {
    answers['query OutcomeIntents('] = ({ version }) => version
      ? { outcomeIntents: { rows: version === 1 ? [publication({ version: 1, retired: true, trial: null, publisher: 'first@example.com' })] : [], nextCursor: null } }
      : { outcomeIntents: { rows: [publication({ version: 101 })], nextCursor: 'more' } };
    show('/outcome-intents/room-201-comfort?version=1');
    await screen.findByText(/first@example.com/);
    expect(sent('query OutcomeIntents(').slice(-1)[0][2]).toMatchObject({ token: 'room-201-comfort', version: 1 });
    cleanup();
    show('/outcome-intents/room-201-comfort?version=0');
    await waitFor(() => expect(screen.queryByText(/Loading outcome intents/)).toBeNull());
    expect(sent('query OutcomeIntents(').every(call => call[2].version !== 0)).toBe(true);
  });

  it('says why a run ended and that its last change may still apply', async () => {
    answers['query OutcomeExecutions('] = runs(active({ state: 'CLOSED', stoppedAt: minutes(-5), stopCode: 'OVERSHOOT', deliveryStatus: 'HANDED' }));
    show();
    expect((await screen.findAllByText(/crossed the whole wanted range/)).length).toBe(1);
    screen.getByText(/It may still apply, also after Stop/);
    screen.getByText('OVERSHOOT');
  });

  it.each<[OutcomeDeliveryStatus, RegExp]>([['UNKNOWN', /not known whether the last change reached the device/], ['REPORTED', /has not confirmed that it applied it/], ['APPLIED', /confirmed as applied/]])(
    'tells what became of the last change when its delivery is %s', async (deliveryStatus, words) => {
      answers['query OutcomeExecutions('] = runs(active({ lastBulkChange: null, deliveryStatus }));
      show();
      await screen.findByText(words);
      screen.getByText('Not kept any more');
    });
});
