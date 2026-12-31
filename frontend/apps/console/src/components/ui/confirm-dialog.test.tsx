// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The dialog sits above the router and outlives the page that asked. Its answer must not act in a
// tenant or session other than the one the question was asked in.

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ selectTenant: vi.fn(), stepUp: vi.fn(), verifyMfa: vi.fn() }));
vi.mock('@/lib/api/user-management', () => ({
  login: vi.fn(), logout: vi.fn(), refresh: vi.fn(), getIdentityMemberships: vi.fn(),
  selectTenant: h.selectTenant, stepUp: h.stepUp, verifyMfa: h.verifyMfa,
}));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: vi.fn() }) }));

import { AuthProvider, useAuth } from '@/auth/AuthProvider';
import { ConfirmProvider, useConfirm } from './confirm-dialog';

const future = Math.floor(Date.now() / 1000) + 3600;
const jwt = (claims: object) => `h.${btoa(JSON.stringify({ exp: future, ...claims })).replace(/=+$/, '')}.s`;
const pair = (tenant: string, jti = 'a') => ({ accessToken: jwt({ tenant, username: 'ann', jti }), refreshToken: jwt({ tenant, jti: `r-${jti}` }) });
const IDENTITY = jwt({ jti: 'identity' });

let auth: ReturnType<typeof useAuth>;
let confirm: ReturnType<typeof useConfirm>;
function Grab() {
  auth = useAuth();
  confirm = useConfirm();
  return null;
}
async function ask() {
  render(<AuthProvider><ConfirmProvider><Grab /></ConfirmProvider></AuthProvider>);
  const answer = vi.fn();
  act(() => { void confirm({ title: 'Remove the member?' }).then(answer); });
  await screen.findByRole('dialog');
  return answer;
}

beforeEach(() => {
  window.localStorage.setItem('dc-auth', JSON.stringify(pair('a')));
  window.localStorage.setItem('dc-identity', JSON.stringify({ identityToken: IDENTITY, superuser: false, memberships: [] }));
});
afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

it('answers no when a pending switch to another tenant completes', async () => {
  h.selectTenant.mockResolvedValue(pair('b'));
  const answer = await ask();
  await act(async () => { await auth.selectTenant(IDENTITY, 'b'); });
  expect(answer).toHaveBeenCalledExactlyOnceWith(false);
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
});

it('answers no when someone else signs in', async () => {
  h.verifyMfa.mockResolvedValue({ identityToken: jwt({ jti: 'other' }), superuser: true, memberships: [] });
  const answer = await ask();
  await act(async () => { await auth.verifyMfa('held', '123456'); });
  expect(answer).toHaveBeenCalledExactlyOnceWith(false);
});

it('stays open when the same session only renews its tokens', async () => {
  h.stepUp.mockResolvedValue(pair('a', 'fresh'));
  const answer = await ask();
  await act(async () => { await auth.stepUp('123456'); });
  expect(answer).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
  await waitFor(() => expect(answer).toHaveBeenCalledExactlyOnceWith(true));
});

it('keeps its question and labels while the closing animation runs', async () => {
  // jsdom runs no animations: name one per state, which is what the dialog waits for before it unmounts.
  const real = window.getComputedStyle.bind(window);
  const styles = vi.spyOn(window, 'getComputedStyle').mockImplementation((el, pseudo) => new Proxy(real(el, pseudo), {
    get: (style, key) => {
      if (key === 'animationName') return (el as HTMLElement).dataset.state === 'closed' ? 'exit' : 'enter';
      const value = Reflect.get(style, key, style);
      return typeof value === 'function' ? value.bind(style) : value;
    },
  }));
  try {
    render(<AuthProvider><ConfirmProvider><Grab /></ConfirmProvider></AuthProvider>);
    act(() => { void confirm({ title: 'Withdraw it?', description: 'For good.', confirmLabel: 'Withdraw', cancelLabel: 'Keep', destructive: false }); });
    const dialog = await screen.findByRole('dialog');
    const before = dialog.innerHTML;
    fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }));
    await waitFor(() => expect(dialog.dataset.state).toBe('closed'));
    expect(dialog.isConnected).toBe(true);
    expect(dialog.innerHTML).toBe(before);
  } finally {
    styles.mockRestore();
  }
});
