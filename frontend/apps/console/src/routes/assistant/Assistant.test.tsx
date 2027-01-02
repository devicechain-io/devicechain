// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { GraphQLRequestError, type DecodedClaims } from '@devicechain/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { stopTenantWork } from '@/auth/tenantSession';
import type { AssistantAnswer } from '@/lib/api/assistant';
import { assistantChanges } from '@/lib/api/assistant-status';
import { alarm, answered, device, fromDevice, part, readings, rule, state } from './fixtures';
import { IDLE_MS } from './useConversation';

const h = vi.hoisted(() => ({ claims: null as DecodedClaims | null, present: true, status: vi.fn(), ask: vi.fn() }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims }) }));
vi.mock('@/lib/capabilities', async (orig) => ({ ...(await orig<object>()), useAreaPresent: () => h.present }));
vi.mock('@/lib/api/assistant-status', async (orig) => ({ ...(await orig<object>()), getAssistantStatus: () => h.status() }));
vi.mock('@/lib/api/assistant', () => ({ askAssistant: (...args: unknown[]) => h.ask(...args) }));

import { AssistantButton } from './AssistantButton';
// Loaded here so that a test's first wait does not also pay for loading it.
import './OfferedAssistant';

const member = { typ: 'access', tenant: 'acme', username: 'ada', authorities: ['ai:assistant'], scopeAnchors: [] } as unknown as DecodedClaims;
const button = () => screen.findByRole('button', { name: 'Assistant' });

beforeEach(() => {
  h.claims = member;
  h.present = true;
  h.status.mockReset().mockResolvedValue({ instanceEnabled: true, tenantEnabled: true });
  h.ask.mockReset();
});
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); });

const mount = () => render(<MemoryRouter><AssistantButton /></MemoryRouter>);
async function open() {
  const view = mount();
  fireEvent.click(await button());
  await screen.findByRole('dialog');
  return view;
}
function ask(question: string) {
  fireEvent.change(screen.getByRole('textbox'), { target: { value: question } });
  fireEvent.keyDown(screen.getByRole('textbox'), { key: 'Enter' });
}
async function show(answer: AssistantAnswer) {
  h.ask.mockResolvedValue(answer);
  await open();
  ask('how is pump-1?');
  await screen.findByText('The answer is ready.');
  return screen.getByRole('dialog');
}

describe('who is offered the assistant', () => {
  it.each<[string, () => void]>([
    ['the instance is off', () => h.status.mockResolvedValue({ instanceEnabled: false, tenantEnabled: true })],
    ['the tenant is off', () => h.status.mockResolvedValue({ instanceEnabled: true, tenantEnabled: false })],
    ['the status cannot be read', () => h.status.mockRejectedValue(new Error('no'))],
    ['the area is not deployed', () => { h.present = false; }],
    ['the member lacks the right', () => { h.claims = { ...member, authorities: ['device:read', 'ai:assistant-policy'] }; }],
    ['the member is limited to a customer', () => { h.claims = { ...member, scopeAnchors: ['customer:north'] }; }],
    ['a superuser acts inside the tenant', () => { h.claims = { ...member, authorities: ['*'], actingAsSuperuser: true }; }],
    ['an agent holds the session', () => { h.claims = { ...member, agentOrigin: true }; }],
  ])('nobody when %s', async (_, close) => {
    close();
    mount();
    await act(async () => { await Promise.resolve(); });
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('a member with the right and both switches on, also right after the switch was turned', async () => {
    h.status.mockResolvedValue({ instanceEnabled: true, tenantEnabled: false });
    mount();
    await act(async () => { await Promise.resolve(); });
    expect(screen.queryByRole('button')).toBeNull();
    h.status.mockResolvedValue({ instanceEnabled: true, tenantEnabled: true });
    act(() => { assistantChanges.dispatchEvent(new Event('change')); });
    await button();
  });
});

describe('a question', () => {
  it('is sent once, with the language, and says before that its text leaves the tenant', async () => {
    h.ask.mockResolvedValue({ outcome: 'CANNOT_ANSWER', parts: [] });
    await open();
    expect(screen.getByText(/Your organization's model provider receives your question, including anything you type into it/)).toBeTruthy();
    ask('  which pumps are offline?  ');
    await screen.findByText(/cannot answer that yet/);
    expect(h.ask.mock.calls.map((call) => call.slice(0, 2))).toEqual([['which pumps are offline?', 'en']]);
  });

  it('is not sent when blank, too long in bytes, or while another is open', async () => {
    h.ask.mockReturnValue(new Promise(() => {}));
    await open();
    ask('   ');
    ask('泵'.repeat(1366));
    await screen.findByText(/too long/);
    expect(h.ask).not.toHaveBeenCalled();
    ask('first');
    await waitFor(() => expect(h.ask).toHaveBeenCalledTimes(1));
    ask('second');
    expect(h.ask).toHaveBeenCalledTimes(1);
  });

  it('can be stopped, and its late answer is not shown', async () => {
    let answer!: (value: AssistantAnswer) => void;
    h.ask.mockReturnValue(new Promise((resolve) => { answer = resolve; }));
    await open();
    ask('how is pump-1?');
    await waitFor(() => expect(h.ask).toHaveBeenCalled());
    fireEvent.click(screen.getByRole('button', { name: 'Stop' }));
    expect((h.ask.mock.calls[0][2] as AbortSignal).aborted).toBe(true);
    await act(async () => { answer(answered(part('DEVICES', { devices: { total: 1, rows: [device('late-pump', null)] } }))); });
    expect(screen.getByText(/^Stopped\./)).toBeTruthy();
    expect(screen.queryByText('late-pump')).toBeNull();
  });

  it.each([
    ['INFERENCE_RATE_LIMITED', /100 assistant questions a day/], ['INFERENCE_NOT_ALLOWED', /cannot be used in this tenant/], ['INFERENCE_TIMED_OUT', /in time/],
    ['INFERENCE_MISCONFIGURED', /operator has to correct/], ['INFERENCE_REFUSED', /no complete answer/], [undefined, /could not be answered/],
  ])('that fails with %s says why in our own words', async (code, words) => {
    h.ask.mockRejectedValue(new GraphQLRequestError('server words', 200, [{ message: 'server words', extensions: { code } }] as never));
    await open();
    ask('q');
    expect((await screen.findByRole('alert')).textContent).toMatch(words);
    expect(screen.queryByText(/server words/)).toBeNull();
  });
});

describe('an answer', () => {
  it('tells unknown, absent and empty apart', async () => {
    const panel = await show(answered(
      part('ACTIVE_ALARMS', { known: false }), part('DEVICE_STATUS', { device: 'pump-9', absent: true }), part('DEVICES', { devices: { total: 0, rows: [] } }),
    ));
    const looks = ['unknown', 'absent', 'empty'].map((kind) => panel.querySelectorAll(`[data-part="${kind}"]`));
    expect(looks.map((found) => found.length)).toEqual([1, 1, 1]);
    expect(new Set(looks.map(([found]) => found.className)).size).toBe(3);
    expect(looks.map(([found]) => found.textContent)).toEqual([
      expect.stringContaining('could not be read'), 'You have no device with this ID.', 'No devices match.']);
  });

  it('keeps each part of a device unknown on its own', async () => {
    const panel = await show(answered(part('DEVICE_STATUS', { device: 'pump-1', status: { device: device('pump-1', 'Pump one'), stateKnown: false, state: null, readings: null, alarms: { total: 0, rows: [] } } })));
    expect(panel.querySelectorAll('[data-part="unknown"]')).toHaveLength(2);
    expect(panel.textContent).toContain('No active alarms.');
    expect(panel.textContent).not.toContain('never reported');
    expect(panel.textContent).not.toContain('No readings yet.');
  });

  it('shows what others wrote as plain text with its source, and links only a valid ID', async () => {
    const markup = '<a href="https://evil.example">open</a><img src=x onerror=alert(1)>[go](javascript:alert(1))\u202E';
    const panel = await show(answered(
      part('DEVICES', { nameContains: 'https://evil.example', devices: { total: 3, rows: [device('pump-1', markup, 'https://evil.example/x'), device('../admin', null), device('a/b?c', null)] } }),
      part('DRAFT_RULE', { rules: { total: 1, rows: [rule('hot', { profile: '//evil.example', definition: fromDevice(markup) })] } }),
      part('ACTIVE_ALARMS', { alarms: { total: 1, rows: [alarm('a1', { device: 'pump-1', key: fromDevice(markup) })] } }),
    ));
    expect(within(panel).getAllByRole('link').map((link) => link.getAttribute('href'))).toEqual(['/devices/pump-1']);
    expect(panel.querySelector('img')).toBeNull();
    expect(panel.textContent).toContain('<a href="https://evil.example">open</a>');
    expect(panel.textContent).toContain('\\u202E');
    expect(within(panel).getAllByRole('img', { name: 'May come from a device' }).length).toBeGreaterThan(2);
    expect(within(panel).getAllByRole('img', { name: 'From tenant configuration' }).length).toBeGreaterThan(0);
  });

  it('never claims that somebody was notified or that a rule runs, and says what a hold is', async () => {
    const panel = await show(answered(
      part('ACTIVE_ALARMS', { alarms: { total: 40, rows: [alarm('a1', { heldUntil: '2026-12-30T18:00:00Z' }), alarm('a2', { holdKnown: false })] } }),
      part('DRAFT_RULES', { rules: { total: 2, rows: [rule('hot'), rule('new', { publication: 'NEVER_PUBLISHED', activeVersion: null, enabledInDraft: false })] } }),
    ));
    for (const words of ['Showing 2 of 40.', 'held for maintenance until', 'Unknown whether maintenance holds', 'does not say whether anybody was notified',
      'published version 3, which may differ', 'never published', 'Switched off in the draft', 'does not say whether a rule runs']) expect(panel.textContent).toContain(words);
  });

  it('shows a device with its connection and readings', async () => {
    const panel = await show(answered(part('DEVICE_STATUS', { device: 'pump-1', status: { device: device('pump-1', 'Pump one'), stateKnown: true, state, readings, alarms: { total: 0, rows: [] } } })));
    for (const words of ['Online.', '7.42', 'bar', 'manual']) expect(panel.textContent).toContain(words);
    expect(panel.querySelector('[data-part="unknown"]')).toBeNull();
  });

  it('that is not understood says that nothing was looked up', async () => {
    const panel = await show({ outcome: 'NOT_UNDERSTOOD', parts: [] });
    expect(panel.textContent).toContain('nothing was looked up');
  });
});

describe('the memory', () => {
  const secret = 'the secret question';
  async function answeredOnce() {
    h.ask.mockResolvedValue({ outcome: 'CANNOT_ANSWER', parts: [] });
    const view = await open();
    ask(secret);
    await screen.findByText(/cannot answer that yet/);
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'half a question' } });
    return view;
  }
  const reopened = async () => {
    if (!screen.queryByRole('dialog')) fireEvent.click(await button());
    await screen.findByRole('dialog');
    expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('');
    expect(screen.queryByText(secret)).toBeNull();
  };

  it('survives closing the panel and is nowhere but in the page', async () => {
    await answeredOnce();
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    expect(screen.queryByText(secret)).toBeNull();
    fireEvent.click(await button());
    expect(await screen.findByText(secret)).toBeTruthy();
    const held = (store: Storage) => Array.from({ length: store.length }, (_, i) => store.getItem(store.key(i)!));
    localStorage.setItem('control', 'read back');
    expect(held(localStorage)).toContain('read back');
    localStorage.removeItem('control');
    expect(JSON.stringify([held(localStorage), held(sessionStorage), location.href, history.state])).not.toContain('question');
  });

  it('is dropped by a new sign-in or tenant, with the open question', async () => {
    await answeredOnce();
    h.ask.mockReturnValue(new Promise(() => {}));
    ask('open');
    await waitFor(() => expect(h.ask).toHaveBeenCalledTimes(2));
    act(() => stopTenantWork());
    expect((h.ask.mock.calls[1][2] as AbortSignal).aborted).toBe(true);
    await reopened();
  });

  it('is dropped with the shell, which sign-out takes away', async () => {
    const view = await answeredOnce();
    h.ask.mockReturnValue(new Promise(() => {}));
    ask('open');
    await waitFor(() => expect(h.ask).toHaveBeenCalledTimes(2));
    view.unmount();
    expect((h.ask.mock.calls[1][2] as AbortSignal).aborted).toBe(true);
    await open();
    await reopened();
  });

  it('is dropped after 15 minutes without use by the clock, also when the timers slept', async () => {
    await answeredOnce();
    const start = Date.now();
    const now = vi.spyOn(Date, 'now').mockReturnValue(start + IDLE_MS - 1000);
    act(() => { document.dispatchEvent(new Event('visibilitychange')); });
    expect(screen.getByText(secret)).toBeTruthy();
    now.mockReturnValue(start + IDLE_MS + 1000);
    act(() => { document.dispatchEvent(new Event('visibilitychange')); });
    await reopened();
  });

  it('is dropped by the timer in an open panel, unless it is used', async () => {
    await answeredOnce();
    vi.useFakeTimers({ now: Date.now() });
    // The interval was started on real timers: a change starts it anew.
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }));
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'half a question' } });
    act(() => { vi.advanceTimersByTime(IDLE_MS - 60_000); });
    fireEvent.pointerDown(screen.getByRole('dialog'));
    act(() => { vi.advanceTimersByTime(IDLE_MS - 60_000); });
    expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('half a question');
    act(() => { vi.advanceTimersByTime(90_000); });
    expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('');
  });

  it('is dropped by Clear', async () => {
    await answeredOnce();
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }));
    await reopened();
  });
});
