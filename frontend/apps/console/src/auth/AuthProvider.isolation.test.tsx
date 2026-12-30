// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What one person was shown must not stay on screen for the next one, nor after their own rights
// changed. These drive the real AuthProvider, over a page keyed as AppLayout keys its own. The page
// holds a draft, as an open form does, so "kept" and "dropped" are read off the page itself.

import { getAuthSessionGeneration, resolveAuthToken, viewerKey } from '@devicechain/client';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ refresh: vi.fn() }));
vi.mock('@/lib/api/user-management', () => ({ refresh: h.refresh }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: vi.fn() }) }));

import { AuthProvider, useAuth } from './AuthProvider';
import { tenantSessionSignal } from './tenantSession';

const jwt = (claims: Record<string, unknown>) => `h.${btoa(JSON.stringify(claims)).replace(/=+$/, '')}.s`;
const now = Math.floor(Date.now() / 1000);
const viewer = { tenant: 'acme', username: 'alice', roles: ['viewer'], authorities: ['device:read', 'alarm:read'], scp: ['customer:a', 'customer:b'] };
const pair = (claims: Record<string, unknown> = {}, exp = now + 3600) => ({
  accessToken: jwt({ ...viewer, ...claims, exp }),
  refreshToken: jwt({ ...viewer, ...claims, exp: now + 7200, jti: `r-${exp}` }),
});
const identity = (username: string, jti = 'i') => ({
  identityToken: jwt({ username, exp: now + 3600, jti }), superuser: true, memberships: [],
});

let auth: ReturnType<typeof useAuth>;
function Page() {
  const [draft, setDraft] = useState('');
  return <input aria-label="draft" value={draft} onChange={(e) => setDraft(e.target.value)} />;
}
function Shell() {
  auth = useAuth();
  return auth.isAuthenticated ? <Page key={viewerKey(auth.claims)} /> : <p>signed out</p>;
}

const store = (key: string, value: unknown) =>
  value ? window.localStorage.setItem(key, JSON.stringify(value)) : window.localStorage.removeItem(key);

function mount(tokens = pair()) {
  store('dc-auth', tokens);
  store('dc-identity', identity('alice'));
  render(<AuthProvider><Shell /></AuthProvider>);
  fireEvent.change(screen.getByLabelText('draft'), { target: { value: 'unsaved' } });
  return { signal: tenantSessionSignal(), generation: getAuthSessionGeneration() };
}
const draft = () => (screen.getByLabelText('draft') as HTMLInputElement).value;

// The browser tells every OTHER tab, after the write.
function otherTab(key: 'dc-auth' | 'dc-identity', value: unknown) {
  act(() => {
    store(key, value);
    window.dispatchEvent(new StorageEvent('storage', { key }));
  });
}

beforeEach(() => {
  h.refresh.mockReset();
  window.localStorage.clear();
});
afterEach(cleanup);

describe('another tab changes the stored session', () => {
  it('ends this tab when the other tab signs out', async () => {
    const before = mount();
    otherTab('dc-auth', null);
    expect(screen.getByText('signed out')).toBeTruthy();
    expect(auth.claims).toBeNull();
    expect(before.signal.aborted).toBe(true);
    expect(getAuthSessionGeneration()).toBeGreaterThan(before.generation);
    expect(await resolveAuthToken()).toBeNull();
    otherTab('dc-identity', null);
    expect(auth.isIdentityAuthenticated).toBe(false);
    expect(auth.superuser).toBe(false);
  });

  it('ends this tab when the other tab signs in as someone else, and keeps what that tab stored', async () => {
    const before = mount();
    const theirs = pair({ username: 'bob' });
    otherTab('dc-auth', theirs);
    otherTab('dc-identity', identity('bob'));
    expect(screen.getByText('signed out')).toBeTruthy();
    expect(auth.isIdentityAuthenticated).toBe(false);
    expect(getAuthSessionGeneration()).toBeGreaterThan(before.generation);
    expect(await resolveAuthToken()).toBeNull();
    expect(JSON.parse(window.localStorage.getItem('dc-auth')!)).toEqual(theirs);
    expect(JSON.parse(window.localStorage.getItem('dc-identity')!)).toEqual(identity('bob'));
  });

  it('drops a refresh that answers after the other tab signed in as someone else', async () => {
    let answer!: (p: ReturnType<typeof pair>) => void;
    h.refresh.mockReturnValue(new Promise((resolve) => { answer = resolve; }));
    mount(pair({}, now + 5));
    const asked = resolveAuthToken();
    await vi.waitFor(() => expect(h.refresh).toHaveBeenCalled());
    const theirs = pair({ username: 'bob' });
    otherTab('dc-auth', theirs);
    await act(async () => { answer(pair()); expect(await asked).toBeNull(); });
    expect(screen.getByText('signed out')).toBeTruthy();
    expect(JSON.parse(window.localStorage.getItem('dc-auth')!)).toEqual(theirs);
  });

  it('takes over the narrower rights the other tab was given', async () => {
    const before = mount();
    const narrower = pair({ scp: ['customer:a'] });
    otherTab('dc-auth', narrower);
    expect(draft()).toBe('');
    expect(before.signal.aborted).toBe(true);
    expect(await resolveAuthToken()).toBe(narrower.accessToken);
  });

  it.each([
    ['refreshes with the same rights', 'dc-auth', pair({}, now + 4000), false],
    ['renews its own sign-in', 'dc-identity', identity('alice', 'renewed'), false],
    ['opens another tenant', 'dc-auth', pair({ tenant: 'other' }), true],
  ] as const)('keeps this tab signed in, with its draft, when the other tab %s', (_label, key, value, stopped) => {
    const before = mount();
    otherTab(key, value);
    expect(draft()).toBe('unsaved');
    expect(auth.claims?.tenant).toBe('acme');
    expect(auth.isIdentityAuthenticated).toBe(true);
    expect(before.signal.aborted).toBe(stopped);
    expect(getAuthSessionGeneration()).toBe(before.generation);
  });
});

describe('a token refresh', () => {
  const refreshTo = async (next: ReturnType<typeof pair>) => {
    const before = mount(pair({}, now + 5));
    h.refresh.mockResolvedValue(next);
    await act(async () => { expect(await resolveAuthToken()).toBe(next.accessToken); });
    expect(JSON.parse(window.localStorage.getItem('dc-auth')!)).toEqual(next);
    expect(auth.isAuthenticated).toBe(true);
    return before;
  };

  it.each([
    ['a narrower customer scope', { scp: ['customer:a'] }],
    ['fewer authorities', { authorities: ['device:read'] }],
  ])('drops what was shown when it brings %s', async (_label, claims) => {
    const before = await refreshTo(pair(claims));
    expect(draft()).toBe('');
    expect(before.signal.aborted).toBe(true);
    expect(getAuthSessionGeneration()).toBeGreaterThan(before.generation);
  });

  it('keeps everything when the rights are the same, in whatever order they are listed', async () => {
    const before = await refreshTo(pair({
      scp: [...viewer.scp].reverse(), authorities: [...viewer.authorities].reverse(),
    }));
    expect(draft()).toBe('unsaved');
    expect(before.signal.aborted).toBe(false);
    expect(getAuthSessionGeneration()).toBe(before.generation);
  });
});
