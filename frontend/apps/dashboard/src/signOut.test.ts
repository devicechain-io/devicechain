// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { endServerSession, finishSignOut } from './signOut';
import { LOGOUT, SELECT_TENANT } from './queries';

const fetchLogout = vi.fn<typeof fetch>();
const confirmed = (providerSignOutUrl: string | null) => Response.json({ data: { logout: { providerSignOutUrl } } });
beforeEach(() => {
  fetchLogout.mockReset();
  vi.stubGlobal('fetch', fetchLogout);
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('endServerSession', () => {
  it('sends the refresh token to the logout mutation, anonymously', async () => {
    fetchLogout.mockResolvedValue(confirmed(null));
    expect(await endServerSession('rt-1')).toEqual({ ended: true, providerSignOut: null });
    expect(fetchLogout).toHaveBeenCalledTimes(1);
    const [path, request] = fetchLogout.mock.calls[0];
    expect(path).toBe('/api/user-management/graphql');
    expect(JSON.parse(String(request?.body))).toEqual({ query: String(LOGOUT), variables: { token: 'rt-1' } });
    expect(new Headers(request?.headers).has('Authorization')).toBe(false);
  });

  it('reports a failure, and logs the cause rather than swallowing it', async () => {
    const log = vi.spyOn(console, 'error').mockImplementation(() => {});
    fetchLogout.mockRejectedValue(new Error('Failed to fetch'));
    expect(await endServerSession('rt-1')).toEqual({ ended: false, providerSignOut: null });
    expect(log).toHaveBeenCalledTimes(1);
  });

  it('reports a server that answers without confirming', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    fetchLogout.mockResolvedValue(Response.json({ data: { logout: null } }));
    expect(await endServerSession('rt-1')).toEqual({ ended: false, providerSignOut: null });
  });

  it('hands back the provider sign-out address the server answered', async () => {
    const at = 'https://idp.example.com/logout?client_id=dc&post_logout_redirect_uri=https%3A%2F%2Fdc.example.com%2Fdash%2F';
    fetchLogout.mockResolvedValue(confirmed(at));
    expect(await endServerSession('rt-1')).toEqual({ ended: true, providerSignOut: at });
  });

  it('drops a provider address no browser should be sent to', async () => {
    fetchLogout.mockResolvedValue(confirmed('javascript:alert(1)'));
    expect(await endServerSession('rt-1')).toEqual({ ended: true, providerSignOut: null });
  });

  it('has nothing to end without a token, and does not call the server', async () => {
    expect(await endServerSession(null)).toEqual({ ended: true, providerSignOut: null });
    expect(fetchLogout).not.toHaveBeenCalled();
  });
});

// What App's sign-out does with the answer: report a failure, and leave for the provider
// only after the server confirmed.
describe('finishSignOut', () => {
  const at = 'https://idp.example.com/logout?client_id=dc';

  it('reports a hung logout at five seconds and ignores late provider confirmation', async () => {
    vi.useFakeTimers();
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const reportFailed = vi.fn();
    const leave = vi.fn();
    let confirm!: (response: Response) => void;
    fetchLogout.mockImplementation(() => new Promise((resolve) => { confirm = resolve; }));
    try {
      const pending = finishSignOut('rt-1', reportFailed, leave);
      await vi.advanceTimersByTimeAsync(4_999);
      expect(reportFailed).not.toHaveBeenCalled();
      await vi.advanceTimersByTimeAsync(1);
      expect(reportFailed).toHaveBeenCalledExactlyOnceWith(true);

      confirm(confirmed(at));
      await pending;
      await vi.advanceTimersByTimeAsync(0);
      expect(leave).not.toHaveBeenCalled();
      expect(reportFailed).toHaveBeenCalledExactlyOnceWith(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it('sends the browser to the provider address once the server confirmed', async () => {
    fetchLogout.mockResolvedValue(confirmed(at));
    const failed: boolean[] = [];
    const left: string[] = [];
    await finishSignOut('rt-1', (f) => failed.push(f), (u) => left.push(u));
    expect(failed).toEqual([false]);
    expect(left).toEqual([at]);
  });

  it('stays here when the server answered no provider address', async () => {
    fetchLogout.mockResolvedValue(confirmed(null));
    const failed: boolean[] = [];
    const left: string[] = [];
    await finishSignOut('rt-1', (f) => failed.push(f), (u) => left.push(u));
    expect(failed).toEqual([false]);
    expect(left).toEqual([]);
  });

  it('reports the failure and never leaves when the server did not confirm', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    fetchLogout.mockRejectedValue(new Error('Failed to fetch'));
    const failed: boolean[] = [];
    const left: string[] = [];
    await finishSignOut('rt-1', (f) => failed.push(f), (u) => left.push(u));
    expect(failed).toEqual([true]);
    expect(left).toEqual([]);
  });
});

describe('the documents', () => {
  // The viewer can only sign out server-side if sign-in handed it the refresh token.
  it('selectTenant asks for the refresh token', () => {
    expect(String(SELECT_TENANT)).toContain('refreshToken');
  });
  it('logout takes the token and names this app to come back to', () => {
    expect(String(LOGOUT)).toMatch(/logout\(token: \$token, returnTo: DASHBOARD\)/);
    expect(String(LOGOUT)).toContain('providerSignOutUrl');
  });
});
