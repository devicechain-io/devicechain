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
import { active, approval, approved, DIGEST, minutes, publication, run, SPEC, TERMS, trial } from './fixtures';
import type { OutcomeDeliveryStatus } from '@/gql/outcome-runs/graphql';
import OutcomeIntentPage from './OutcomeIntentPage';
import OutcomeIntentsPage from './OutcomeIntentsPage';

const ALL = ['intent:read', 'intent:write', 'intent:actuation-policy', 'device:read', 'device:write', 'fleet:operate'];
type Handler = (variables: Record<string, unknown>) => unknown;
let answers: Record<string, Handler>;
const refuse = (message: string, code?: string) => () => { throw new GraphQLRequestError(message, 200, [{ message, ...code && { extensions: { code } } }]); };
const unserved = refuse('the observation seam query is not served');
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

  it('stays on the page of an intent when the Preview is off and the permission has ended', async () => {
    answers['query CheckOutcomeIntent('] = unserved;
    answers['query OutcomeExecutions('] = runs(active({ confirmedUntil: minutes(-9), state: 'EXPIRED' }));
    answers['query OutcomeStopTargets('] = targets(target);
    show();
    expect((await button('Stop room-201-comfort, version 3')).disabled).toBe(false);
    await screen.findByText(/The permission ended and cannot be renewed/);
    expect(screen.queryByText('May change the setting')).toBeNull();
    // Still there once everything the page asks for has answered.
    await button('Stop room-201-comfort, version 3');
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
  it('lists what the trial still lacks and offers no review', async () => {
    answers['query OutcomeIntents('] = rows(publication({ trial: trial({ since: minutes(-600), coveredMinutes: 590, longestGapMinutes: 850, counts: false }) }));
    show();
    await screen.findByText(/A full 24 hours/);
    screen.getByText(/At least 1,296 minutes .* So far: 590/); screen.getByText(/The longest now is 850/);
    screen.getByText(/records what it would do and changes nothing/);
    expect(screen.queryByRole('button', { name: 'Ask for a review' })).toBeNull();
  });

  it('asks for a review of exactly the trial it shows', async () => {
    answers['query OutcomeIntents('] = rows(publication({ evidenceDigest: 'outcome:sha256:shown' }));
    show();
    fireEvent.click(await button('Ask for a review'));
    await waitFor(() => expect(sent('mutation RequestOutcomeReview(')).toHaveLength(1));
    expect(sent('mutation RequestOutcomeReview(')[0][2]).toEqual({ token: 'room-201-comfort', version: 3, digest: 'outcome:sha256:shown' });
  });

  it('does not suggest that an approval runs anything', async () => {
    answers['query OutcomeIntents('] = rows(publication({ approval: approved(), reviewedEvidence: trial() }));
    show();
    await screen.findByText(/The approval alone changes nothing/);
    screen.getAllByText('Approved, not started');
    fireEvent.click(await button('Set the terms'));
    await waitFor(() => expect(sent('mutation PrepareOutcomeExecution(')).toHaveLength(1));
  });

  it.each([['approved', []], ['offered', [run()]]])('says that nothing can be started yet, and offers no Start to anyone, when %s', async (_, list) => {
    answers['query OutcomeIntents('] = rows(publication({ approval: approved(), reviewedEvidence: trial() }));
    answers['query OutcomeExecutions('] = runs(...list);
    for (const superuser of [false, true]) {
      h.superuser = superuser;
      show();
      await screen.findByText(/Starting is not available yet, for any equipment/);
      await button('Withdraw this review');
      expect(screen.queryByRole('button', { name: /^Start/ })).toBeNull();
      expect(screen.queryByRole('checkbox')).toBeNull();
      expect(screen.queryByText(/can be started/)).toBeNull();
      cleanup();
    }
  });

  it('calls it unknown when the service says only that it is not served, and still reads, tries and retires', async () => {
    answers['query CheckOutcomeIntent('] = unserved;
    answers['mutation RequestOutcomeReview('] = unserved;
    answers['query OutcomeIntents('] = rows(publication({ evidenceDigest: 'outcome:x' }));
    show();
    await screen.findByText(/It is not known whether this instance takes outcome intents/);
    fireEvent.click(await button('Ask for a review'));
    await screen.findByText(/may be switched off on this instance, or the device service may not be connected/);
    expect(screen.queryByText(/are switched off on this instance/)).toBeNull();
    fireEvent.click(await button('Retire')); await confirmWith('Retire');
    await waitFor(() => expect(sent('mutation RetireOutcomeIntent(')).toHaveLength(1));
  });

  it('points to the inbox only where the Preview is known to be on', async () => {
    answers['query OutcomeIntents('] = rows(publication({ approval: approval(), reviewedEvidence: trial() }));
    show();
    await screen.findByRole('link', { name: /approvals/i });
    cleanup();
    answers['query CheckOutcomeIntent('] = unserved;
    show();
    await screen.findByText(/It is not known whether this instance takes outcome intents/);
    expect(screen.queryByRole('link', { name: /approvals/i })).toBeNull();
    await button('Withdraw this review');
  });

  it('keeps a refused trial ended after its counts were forgotten, and names the cause', async () => {
    answers['query OutcomeIntents('] = rows(publication({ trial: trial({ refusal: 'IMPLAUSIBLE', counts: false }) }));
    show();
    const cause = await screen.findByText(/It ended for good/);
    expect(cause.textContent).toMatch(/publish again\. \S/);
    expect(screen.queryByText('Still missing')).toBeNull();
    expect(screen.queryByText(/is being tried out/)).toBeNull();
  });

  it('shows an expired permit as ended, never as acting', async () => {
    answers['query OutcomeExecutions('] = runs(active({ state: 'EXPIRED', confirmedUntil: minutes(-1) }));
    show();
    expect((await screen.findAllByText('Permission ended')).length).toBeGreaterThan(0);
    expect(screen.queryByText('May change the setting')).toBeNull();
    expect(screen.queryByText(/may change the setting on the device by itself/)).toBeNull();
  });

  it('calls the confirmation due, not the permission ended, when only the clock of this computer says so', async () => {
    answers['query OutcomeExecutions('] = runs(active({ confirmedUntil: minutes(-1) }));
    show();
    await screen.findByText(/does not say that the permission ended/);
    expect(screen.getAllByText('Confirmation due').length).toBeGreaterThan(0);
    expect(screen.queryByText('Permission ended')).toBeNull();
    expect(screen.queryByText(/changes nothing any more/)).toBeNull();
  });

  it.each([['does not answer', refuse('no answer'), /The device service did not answer/],
    ['answers only in part', () => ({ outcomeExecutions: { rows: [], nextCursor: 'more' } }), /Only part of the history was read/]])(
    'says only that it is not known when the device service %s', async (_, answer, words) => {
      answers['query OutcomeIntents('] = rows(publication({ approval: approved(), reviewedEvidence: trial() }));
      answers['query OutcomeExecutions('] = answer;
      show();
      await screen.findByText(/It is not known whether this version is started/);
      expect(screen.getAllByText('Not known if it runs').length).toBeGreaterThan(0);
      expect(screen.getAllByText(words).length).toBeGreaterThan(0);
      expect(screen.queryByText('Approved, not started')).toBeNull();
      expect(screen.queryByText(/The approval alone changes nothing/)).toBeNull();
      expect(screen.queryByText(/Retiring ends the trial/)).toBeNull();
      expect(screen.queryByText(/No offer or run is listed/)).toBeNull();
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
    await screen.findByText(/records what it would do/);
    expect(screen.queryByText(/still started/)).toBeNull();
  });

  it('asks for new evidence when the review it gets back was withdrawn', async () => {
    answers['query OutcomeIntents('] = rows(publication({ evidenceDigest: 'outcome:x', approval: approval({ state: 'REVOKED', revokedAt: minutes(-1) }), reviewedEvidence: trial() }));
    answers['mutation RequestOutcomeReview('] = () => ({ requestIntentActivation: { digest: 'outcome:x', state: 'REVOKED' } });
    show();
    fireEvent.click(await button('Ask for a review'));
    await screen.findByText(/New evidence is needed first/);
    expect(screen.queryByText(/Someone else has to approve it/)).toBeNull();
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
    await screen.findByText(/This version was retired or replaced/);
    screen.getByText(/first@example.com/);
    expect(sent('query OutcomeIntents(').slice(-1)[0][2]).toMatchObject({ token: 'room-201-comfort', version: 1 });
    cleanup();
    show('/outcome-intents/room-201-comfort?version=0');
    await waitFor(() => expect(screen.queryByText(/Loading outcome intents/)).toBeNull());
    expect(sent('query OutcomeIntents(').every(call => call[2].version !== 0)).toBe(true);
  });

  it('says why a run ended and that its last change may still apply', async () => {
    answers['query OutcomeExecutions('] = runs(active({ state: 'CLOSED', stoppedAt: minutes(-5), stopCode: 'OVERSHOOT', deliveryStatus: 'HANDED' }));
    show();
    expect((await screen.findAllByText(/crossed the whole wanted range/)).length).toBe(2);
    screen.getByText(/It may still apply, also after Stop/);
    screen.getByText('OVERSHOOT');
  });

  it('shows the frozen evidence of a review apart from the live trial', async () => {
    answers['query OutcomeIntents('] = rows(publication({ approval: approval(), reviewedEvidence: trial({ coveredMinutes: 1300 }) }));
    show();
    await screen.findByText(/1,300 of 1,440 minutes/); screen.getByText(/1,432 of 1,440 minutes/);
    screen.getByText(/0 of 1 approvals/);
  });

  it.each<[OutcomeDeliveryStatus, RegExp]>([['UNKNOWN', /not known whether the last change reached the device/], ['REPORTED', /has not confirmed that it applied it/], ['APPLIED', /confirmed as applied/]])(
    'tells what became of the last change when its delivery is %s', async (deliveryStatus, words) => {
      answers['query OutcomeExecutions('] = runs(active({ lastBulkChange: null, deliveryStatus }));
      show();
      await screen.findByText(words);
      screen.getByText('Not kept any more');
    });

  describe('Withdraw', () => {
    const A = `sha256:${'a'.repeat(64)}`, B = `sha256:${'b'.repeat(64)}`;
    const REVOKE = 'mutation RevokeIntentApproval(';
    const first = () => approval({ ...approved(), digest: `outcome:${A}` }), second = () => approval({ digest: `outcome:${B}`, round: 2 });
    const withdrawn = () => approval({ ...first(), state: 'REVOKED', revokedAt: minutes(-1) });
    /** The page gets the latest review, a question about one review gets that one. */
    const reviews = (latest: () => object, asked: () => object) => ({ reviewDigest }: Record<string, unknown>) =>
      ({ outcomeIntents: { rows: [publication({ approval: (reviewDigest ? asked() : latest()) as never, reviewedEvidence: trial() })], nextCursor: null } });

    it('sends the digest of the review that failed again, not that of a newer one', async () => {
      answers['query OutcomeIntents('] = reviews(first, withdrawn);
      answers[REVOKE] = refuse('timeout');
      show();
      fireEvent.click(await button('Withdraw this review'));
      // A newer review takes its place by the time the page reads again.
      answers['query OutcomeIntents('] = reviews(second, withdrawn);
      await confirmWith('Withdraw this review');
      await screen.findByText(/not known whether the review was withdrawn everywhere/);
      await screen.findByText(`outcome:${B}`);
      answers[REVOKE] = () => ({ revokeIntentReview: true });
      fireEvent.click(await button('Withdraw it again')); await confirmWith('Withdraw it again');
      await waitFor(() => expect(screen.queryByRole('button', { name: 'Withdraw it again' })).toBeNull());
      expect(sent(REVOKE).map(call => call[2].digest)).toEqual([`outcome:${A}`, `outcome:${A}`]);
      await button('Withdraw this review');
    });

    it('finds a withdrawal the device service has not confirmed beside a newer review', async () => {
      answers['query OutcomeIntents('] = reviews(second, withdrawn);
      answers['query OutcomeExecutions('] = runs(run({ reviewDigest: A }));
      answers[REVOKE] = () => ({ revokeIntentReview: true });
      show();
      await screen.findByText(/device service has not confirmed it/);
      expect(sent('query OutcomeIntents(').filter(call => call[2].reviewDigest).map(call => call[2].reviewDigest)).toEqual([`outcome:${A}`]);
      fireEvent.click(await button('Withdraw it again')); await confirmWith('Withdraw it again');
      await waitFor(() => expect(sent(REVOKE).map(call => call[2].digest)).toEqual([`outcome:${A}`]));
    });

    it('says in plain words that the device service has not confirmed it, without an address', async () => {
      answers['query OutcomeIntents('] = reviews(first, withdrawn);
      answers[REVOKE] = refuse('the review is withdrawn here; repeat it', 'WITHDRAWAL_UNCONFIRMED');
      show();
      fireEvent.click(await button('Withdraw this review'));
      answers['query OutcomeIntents('] = reviews(withdrawn, withdrawn);
      await confirmWith('Withdraw this review');
      await screen.findByText(/A review was withdrawn, but the device service has not confirmed it/);
      await button('Withdraw it again');
      expect(document.body.textContent).not.toMatch(/https?:|repeat it/);
    });

    it('is not offered for a review that ended with nothing held for it', async () => {
      answers['query OutcomeIntents('] = reviews(withdrawn, withdrawn);
      show();
      await screen.findByText(/No offer or run is listed/);
      expect(screen.queryByRole('button', { name: /Withdraw/ })).toBeNull();
    });
  });

  it('puts a refusal of the device service in words, without its address', async () => {
    answers['query OutcomeIntents('] = rows(publication({ approval: approved(), reviewedEvidence: trial() }));
    answers['mutation PrepareOutcomeExecution('] = refuse('device-management refused offerOutcomeExecution: svcclient: http://dm:8080/graphql: EVIDENCE_UNAVAILABLE');
    show();
    fireEvent.click(await button('Set the terms'));
    await screen.findByText(/current readings of the device could not be read.*EVIDENCE_UNAVAILABLE/);
    expect(screen.queryByText(/svcclient/)).toBeNull();
  });

  it('calls an older device service an upgrade, not a switched-off Preview', async () => {
    answers['query OutcomeIntents('] = rows(publication({ approval: approved(), reviewedEvidence: trial() }));
    answers['mutation PrepareOutcomeExecution('] = refuse('device-management does not serve offerOutcomeExecution');
    show();
    fireEvent.click(await button('Set the terms'));
    await screen.findByText(/upgrade/);
    expect(screen.queryByText(/switched off on this instance/)).toBeNull();
  });

});
