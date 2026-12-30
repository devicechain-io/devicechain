// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The import end to end: the real page, form, API modules and client. Faked: the network, who is
// signed in, and the ID suggestion.
import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ claims: {} as Record<string, unknown> }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims }) }));
vi.mock('@/lib/capabilities', async (original) => ({ ...(await original<typeof import('@/lib/capabilities')>()), useAreaAbsent: () => false }));
vi.mock('@/components/ui/token-field', () => ({
  TokenField: (p: { id: string; value: string; onChange: (v: string) => void }) => <input id={p.id} value={p.value} onChange={(e) => p.onChange(e.target.value)} />,
}));

import { invalidateTenantSession } from '@/auth/tenantSession';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { alarm, fakeService, metric, metricsPage, plan, ready, refused, rule, rulesPage, unserved } from './fake-service.testutil';
import { PackageImportCard } from './PackageImportCard';
import PackageImportPage from './PackageImportPage';

let service: ReturnType<typeof fakeService>;
beforeEach(() => {
  Element.prototype.scrollIntoView = () => {};
  invalidateTenantSession();
  h.claims = { tenant: 'acme', username: 'ann', authorities: ['*'] };
  service = fakeService();
});
afterEach(() => { cleanup(); service.stop(); });

const page = () => render(<MemoryRouter><ConfirmProvider><PackageImportPage /></ConfirmProvider></MemoryRouter>);
const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }));
const card = (key: string) => within(screen.getByTestId(`alarm-${key}`));
const TEXT = '{"schema":"alarm rules"}';

async function chooseFile(text = TEXT) {
  await screen.findByRole('button', { name: 'Choose a file' });
  fireEvent.change(document.querySelector('input[type=file]')!, { target: { files: [new File([text], 'cold.json')] } });
}
const option = async (name: string) => fireEvent.click(await within(await screen.findByRole('dialog')).findByRole('button', { name: new RegExp(`^${name}`) }));
async function chooseProfile(name = 'Cold store') {
  fireEvent.click(await screen.findByRole('button', { name: /Device profile/ }));
  await option(name);
  await screen.findByRole('button', { name: /Reading of this profile for temperature/ });
}
async function compared() {
  page();
  await chooseFile();
  await chooseProfile();
  fireEvent.change(screen.getByLabelText('ID for too-warm'), { target: { value: 'cold-too-warm' } });
  press('Check against this profile');
  await screen.findByText('3. See what each rule would do');
}
async function confirmAdd(key = 'too-warm') {
  press(`Add ${key} to the draft`);
  const dialog = await screen.findByRole('alertdialog').catch(() => screen.getByRole('dialog'));
  const text = dialog.textContent;
  fireEvent.click(within(dialog).getByRole('button', { name: 'Add to the draft' }));
  return text;
}

describe('importing alarm rules', () => {
  it('adds one rule with exactly the values that were compared, and leads to the change review', async () => {
    await compared();
    expect(card('too-warm').getByText(/8.1 °C for 10 minutes: alarm raised/)).toBeTruthy();
    expect(service.of('ApplyAutomationPackageRule')).toHaveLength(0);

    const asked = await confirmAdd();
    expect(asked).toContain('already enabled');
    expect(asked).toContain("Alarms can trigger the tenant's own notifications.");
    await screen.findByText('cold-too-warm is in the draft');
    expect(service.of('ApplyAutomationPackageRule').map((s) => s.variables)).toEqual([{
      requestId: expect.any(String), packageJson: TEXT, alarmKey: 'too-warm', reviewedDigest: 'digest-too-warm',
      bindings: { profileToken: 'cold', metrics: [{ packageKey: 'temperature', metricKey: 'temperature' }], rules: [{ alarmKey: 'too-warm', ruleToken: 'cold-too-warm' }] },
    }]);
    expect(screen.getByRole('link', { name: /Run the change review/ }).getAttribute('href')).toBe('/device-profiles/cold?tab=change-review');
    expect(screen.getByRole('link', { name: 'Notification policies' }).getAttribute('href')).toBe('/notification-policies');
  });

  it('keeps the choices for the next rule after a visit to the change review', async () => {
    await compared();
    await confirmAdd();
    await screen.findByText('cold-too-warm is in the draft');
    cleanup();
    service.on.PlanAutomationPackage = () => plan([alarm('too-warm', { alreadyPresent: true }), ready('too-cold')]);
    page();
    press(await screen.findByRole('button', { name: 'Check against this profile' }).then(() => 'Check against this profile'));
    expect(await screen.findByRole('button', { name: 'Add too-cold to the draft' })).toBeTruthy();
    expect(card('too-warm').getByText('Already present')).toBeTruthy();
    expect(card('too-warm').queryByRole('button', { name: /^Add/ })).toBeNull();
  });

  it.each([
    ['UNKNOWN_FORMAT', /made by a newer version/], ['INVALID_FILE', /not a file with alarm rules/], ['TOO_MANY', /at most eight/],
  ])('says why a file is refused: %s', async (refusal, text) => {
    service.on.PlanAutomationPackage = () => plan([], { refusal });
    page();
    await chooseFile('{}');
    expect(await screen.findByText(text)).toBeTruthy();
    expect(screen.queryByText('2. Say where it goes')).toBeNull();
  });

  it('does not send a file that is too large', async () => {
    page();
    await chooseFile('x'.repeat(32 * 1024 + 1));
    expect(await screen.findByText(/at most 32 KiB/)).toBeTruthy();
    expect(service.of('PlanAutomationPackage')).toHaveLength(0);
  });

  it.each([
    ['another unit', metric('temperature', 'DOUBLE', '°F'), 'The unit is different.'],
    ['another type', metric('temperature', 'INT', '°C'), 'The type is different.'],
    ['another key', metric('temp', 'DOUBLE', '°C'), 'Same type and unit. Check that it measures the same thing.'],
  ])('leaves a reading with %s for the person to choose', async (_, local, verdict) => {
    service.on.MetricDefinitions = () => metricsPage([local]);
    page();
    await chooseFile();
    await chooseProfile();
    const reading = screen.getByRole('button', { name: /Reading of this profile for temperature/ });
    expect(reading.textContent).toContain('Choose a reading');
    fireEvent.click(reading);
    await option(local.metricKey);
    expect(await screen.findByText(verdict)).toBeTruthy();
  });

  it('does not offer calculated readings', async () => {
    service.on.MetricDefinitions = () => metricsPage([metric('temperature', 'DOUBLE', '°C', { calculated: true })]);
    page();
    await chooseFile();
    await chooseProfile();
    fireEvent.click(screen.getByRole('button', { name: /Reading of this profile for temperature/ }));
    expect(await screen.findByText('No matches.')).toBeTruthy();
  });

  it('explains an unprotected profile once, with the way to its protection, and offers nothing to add', async () => {
    service.on.PlanAutomationPackage = () => plan([alarm('too-warm', { refusals: ['NOT_PROTECTED'] }), alarm('too-cold', { refusals: ['NOT_PROTECTED', 'TOKEN_TAKEN'] })]);
    await compared();
    expect(screen.getAllByText(/published without an approved review/)).toHaveLength(1);
    expect(screen.getByRole('link', { name: 'Open the profile' }).getAttribute('href')).toBe('/device-profiles/cold?tab=change-review');
    expect(card('too-cold').getByText(/already has this ID/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: /to the draft/ })).toBeNull();
  });

  it('puts an existing rule beside the file and marks what is different', async () => {
    service.on.PlanAutomationPackage = () => plan([alarm('too-warm', { boundMetric: 'temperature', refusals: ['ALARM_KEY_IN_USE'], existingRuleTokens: ['hot'] })]);
    service.on.DetectionRules = () => rulesPage([rule('hot', {
      type: 'duration', id: 'hot', severity: 'critical', when: { metric: 'temperature', op: 'gt', threshold: 10 }, hold: '10m', actions: [{ type: 'raiseAlarm', alarmKey: 'too-warm' }],
    })]);
    await compared();
    const row = (name: string) => within(card('too-warm').getByRole('row', { name: new RegExp(`^${name}`) })).getAllByRole('cell').map((c) => c.textContent);
    expect(row('Condition')).toEqual(['above 8\u00a0°C', 'above 10\u00a0°C (different)']);
    expect(row('For how long')).toEqual(['10 minutes', '10 minutes']);
    expect(row('Severity')[1]).toMatch(/critical \(different\)/i);
    expect(card('too-warm').getByText(/never changes an existing rule/)).toBeTruthy();
  });

  it('shows the new result when something changed since the comparison, and adds nothing', async () => {
    await compared();
    service.on.ApplyAutomationPackageRule = () => refused('CONFLICT');
    service.on.PlanAutomationPackage = () => plan([alarm('too-warm', { refusals: ['DRAFT_NOT_CLEAN'] })]);
    await confirmAdd();
    expect(await screen.findByText(/Something changed after you checked/)).toBeTruthy();
    expect(screen.getByText(/One rule goes through approval at a time/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: /to the draft/ })).toBeNull();
  });

  it('repeats the same request when the answer was lost, also after leaving the page', async () => {
    await compared();
    const served = service.on.ApplyAutomationPackageRule;
    service.on.ApplyAutomationPackageRule = () => Promise.reject(new TypeError('connection lost'));
    await confirmAdd();
    await screen.findByText('No confirmation for too-warm yet');
    cleanup();
    page();
    await screen.findByText('No confirmation for too-warm yet');
    expect(screen.queryByRole('button', { name: 'Choose another file' })).toBeNull();
    // A refused repeat does not settle it either: the first try may have added the rule.
    service.on.ApplyAutomationPackageRule = () => refused('BUSY');
    press('Send again');
    await screen.findByText(/in use by another change/);
    service.on.ApplyAutomationPackageRule = served;
    press('Send again');
    await screen.findByText('cold-too-warm is in the draft');
    const requests = service.of('ApplyAutomationPackageRule').map((s) => s.variables);
    expect(requests).toHaveLength(3);
    expect(requests[1]).toEqual(requests[0]);
    expect(requests[2]).toEqual(requests[0]);
  });

  // The panel says that no answer came. The transport's own words beside it say nothing more.
  it('does not put the browser\'s error over a lost answer, but shows what the server said', async () => {
    await compared();
    service.on.ApplyAutomationPackageRule = () => Promise.reject(new TypeError('Failed to fetch'));
    await confirmAdd();
    await screen.findByText('No confirmation for too-warm yet');
    expect(screen.queryByText('Failed to fetch')).toBeNull();
    press('Send again');
    await waitFor(() => expect(service.of('ApplyAutomationPackageRule')).toHaveLength(2));
    await screen.findByRole('button', { name: 'Send again' });
    expect(screen.queryByText('Failed to fetch')).toBeNull();
    service.on.ApplyAutomationPackageRule = () => ({ errors: [{ message: 'the database is read-only' }] });
    press('Send again');
    expect(await screen.findByText('the database is read-only')).toBeTruthy();
    expect(screen.getByText('No confirmation for too-warm yet')).toBeTruthy();
  });

  it('does not say that a rule is there when only its earlier write is confirmed', async () => {
    await compared();
    service.on.ApplyAutomationPackageRule = () => Promise.reject(new TypeError('connection lost'));
    await confirmAdd();
    await screen.findByText('No confirmation for too-warm yet');
    service.on.ApplyAutomationPackageRule = () => ({ applyAutomationPackageRule: { profileToken: 'cold', ruleToken: 'cold-too-warm', replayed: true, drifted: true } });
    press('Send again');
    expect(await screen.findByText('cold-too-warm was added to the draft earlier')).toBeTruthy();
    expect(screen.getByText(/may have been changed or removed/)).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Open the rules of the draft' }).getAttribute('href')).toBe('/device-profiles/cold?tab=detection-rules');
    expect(screen.queryByText(/is in the draft|It is enabled|Publish the profile/)).toBeNull();
  });

  const hot = (metricKey: string) => rule('hot', {
    type: 'duration', id: 'hot', severity: 'major', when: { metric: metricKey, op: 'gt', threshold: 8 }, hold: '10m', actions: [{ type: 'raiseAlarm', alarmKey: 'too-warm' }],
  });

  it('does not call an alarm present when the reading has another unit', async () => {
    service.on.MetricDefinitions = () => metricsPage([metric('temperature', 'DOUBLE', '°F', { name: 'Room air' })]);
    service.on.DetectionRules = () => rulesPage([hot('temperature')]);
    service.on.PlanAutomationPackage = () => plan([alarm('too-warm', {
      boundMetric: 'temperature', refusals: ['METRIC_UNIT_DIFFERS', 'ALARM_KEY_IN_USE'], existingRuleTokens: ['hot'], alreadyPresent: true,
    })]);
    await compared();
    expect(card('too-warm').getByText('Cannot be added')).toBeTruthy();
    expect(card('too-warm').getByText(/has a different unit than the one in the file/)).toBeTruthy();
    expect(card('too-warm').getByRole('row', { name: /^Condition/ }).textContent).toContain('above 8\u00a0°F (different)');
    expect(card('too-warm').queryByText(/Room air is above 8\u00a0°C/)).toBeNull();
    expect(screen.queryByText(/already in the profile\./)).toBeNull();
  });

  it('tells two readings with one name apart', async () => {
    service.on.MetricDefinitions = () => metricsPage(['temperature', 'outlet'].map((key) => metric(key, 'DOUBLE', '°C', { name: 'Water' })));
    service.on.DetectionRules = () => rulesPage([hot('outlet')]);
    service.on.PlanAutomationPackage = () => plan([alarm('too-warm', { boundMetric: 'temperature', refusals: ['ALARM_KEY_IN_USE'], existingRuleTokens: ['hot'] })]);
    await compared();
    const cells = within(card('too-warm').getByRole('row', { name: /^Reading/ })).getAllByRole('cell').map((c) => c.textContent);
    expect(cells).toEqual(['Water (temperature)', 'Water (outlet) (different)']);
  });

  it('leaves no older result to act on when the next comparison fails', async () => {
    await compared();
    service.on.ApplyAutomationPackageRule = () => refused('CONFLICT');
    service.on.MetricDefinitions = () => ({ errors: [{ message: 'the readings cannot be read' }] });
    await confirmAdd();
    expect(await screen.findByText('the readings cannot be read')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /to the draft/ })).toBeNull();
    expect(screen.queryByText('3. See what each rule would do')).toBeNull();
  });

  it('keeps what was typed for a profile while another is looked at, and when the same file is chosen again', async () => {
    await compared();
    const id = () => (screen.getByLabelText('ID for too-warm') as HTMLInputElement).value;
    await chooseProfile('Dry store');
    expect(id()).toBe('');
    await chooseProfile('Cold store');
    expect(id()).toBe('cold-too-warm');
    // What was compared before is compared again before it can be added.
    expect(screen.queryByText('3. See what each rule would do')).toBeNull();
    fireEvent.change(document.querySelector('input[type=file]')!, { target: { files: [new File([TEXT], 'again.json')] } });
    await waitFor(() => expect(service.of('PlanAutomationPackage')).toHaveLength(3));
    await waitFor(() => expect((screen.getByRole('button', { name: 'Check against this profile' }) as HTMLButtonElement).disabled).toBe(false));
    expect(id()).toBe('cold-too-warm');
  });

  it('goes back to the comparison when the first try was refused', async () => {
    await compared();
    service.on.ApplyAutomationPackageRule = () => refused('BUSY');
    await confirmAdd();
    await screen.findByText(/in use by another change/);
    expect(screen.getByRole('button', { name: 'Add too-warm to the draft' })).toBeTruthy();
  });

  it('forgets everything when the session changes while a rule waits for confirmation', async () => {
    await compared();
    press('Add too-warm to the draft');
    await screen.findByText('Add too-warm to the draft?');
    service.session.token = 'bob@other';
    act(() => invalidateTenantSession());
    await screen.findByRole('button', { name: 'Choose a file' });
    await waitFor(() => expect(screen.queryByText('Add too-warm to the draft?')).toBeNull());
    expect(screen.queryByText('Cold rooms')).toBeNull();
    expect(service.of('ApplyAutomationPackageRule')).toHaveLength(0);
  });

  it('never shows or sends the work of the previous session in the next one', async () => {
    await compared();
    let answer = (_: unknown) => {};
    service.on.ApplyAutomationPackageRule = () => new Promise((resolve) => { answer = resolve; });
    await confirmAdd();
    await waitFor(() => expect(service.of('ApplyAutomationPackageRule')).toHaveLength(1));
    cleanup();
    service.session.token = 'bob@other';
    act(() => invalidateTenantSession());
    // The late refusal would have the page compare again, now with the next person's credential.
    await act(async () => answer(refused('CONFLICT')));
    page();
    await screen.findByRole('button', { name: 'Choose a file' });
    expect(screen.queryByText(/too-warm/)).toBeNull();
    expect(service.sent.filter((s) => s.as === 'bob@other').map((s) => s.op)).toEqual(['ExportAutomationPackage']);
  });

  it('keeps an answer that arrives after the session changed out of the next one', async () => {
    let answer = (_: unknown) => {};
    service.on.PlanAutomationPackage = () => new Promise((resolve) => { answer = resolve; });
    page();
    await chooseFile();
    await waitFor(() => expect(service.of('PlanAutomationPackage')).toHaveLength(1));
    act(() => invalidateTenantSession());
    await act(async () => answer(plan([alarm('too-warm')])));
    await screen.findByRole('button', { name: 'Choose a file' });
    expect(screen.queryByText('Cold rooms')).toBeNull();
  });

  it('says what is missing instead of offering the page', async () => {
    h.claims = { tenant: 'acme', username: 'ann', authorities: ['device:read', 'device:write'] };
    page();
    expect(await screen.findByText(/You need permission to read and change devices/)).toBeTruthy();
    expect(service.sent).toHaveLength(0);
  });

  it.each([
    [refused('FEATURE_SWITCHED_OFF'), /turned off on this installation/],
    [refused('FORBIDDEN'), /turned off on this installation/],
    [unserved('Query', 'exportAutomationPackage'), /still being upgraded/],
  ])('says when the installation does not offer it', async (answer, text) => {
    service.on.ExportAutomationPackage = () => answer;
    page();
    expect(await screen.findByText(text)).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Choose a file' })).toBeNull();
  });

  it('is offered on the setup page only by a server that has it on', async () => {
    const offer = () => render(<MemoryRouter><PackageImportCard /></MemoryRouter>);
    offer();
    expect((await screen.findByRole('link', { name: /Import/ })).getAttribute('href')).toBe('/solution-setup/import');
    for (const answer of [unserved('Query', 'exportAutomationPackage'), refused('FEATURE_SWITCHED_OFF')]) {
      cleanup();
      service.on.ExportAutomationPackage = () => answer;
      const asked = service.of('ExportAutomationPackage').length;
      const { container } = offer();
      await waitFor(() => expect(service.of('ExportAutomationPackage')).toHaveLength(asked + 1));
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 20)); });
      expect(container.textContent).toBe('');
    }
  });
});
