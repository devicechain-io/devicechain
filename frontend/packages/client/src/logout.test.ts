// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { requestLogout } from './logout';
import { setAuthTokenGetter, type TypedDocument } from './transport';

const document = `mutation Logout($token: String!) {
  logout(token: $token, returnTo: CONSOLE) { providerSignOutUrl }
}` as unknown as TypedDocument<{ logout: { providerSignOutUrl: string | null } | null }, { token: string }>;
const provider = 'https://idp.example.com/logout';
const confirmed = (providerSignOutUrl: string | null) => Response.json({ data: { logout: { providerSignOutUrl } } });
const fetchLogout = vi.fn<typeof fetch>();

beforeEach(() => {
  fetchLogout.mockReset();
  vi.stubGlobal('fetch', fetchLogout);
});
afterEach(() => {
  setAuthTokenGetter(null);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it('uses one anonymous request per token and returns the confirmed provider URL', async () => {
  vi.useFakeTimers();
  const getToken = vi.fn(async () => 'access');
  setAuthTokenGetter(getToken);
  fetchLogout.mockResolvedValueOnce(confirmed(null)).mockResolvedValueOnce(confirmed(provider));

  await expect(requestLogout(document, ['refresh', 'identity'])).resolves.toBe(provider);
  expect(getToken).not.toHaveBeenCalled();
  expect(fetchLogout.mock.calls.map(([path, request]) => [path, JSON.parse(String(request?.body))])).toEqual([
    ['/api/user-management/graphql', { query: document, variables: { token: 'refresh' } }],
    ['/api/user-management/graphql', { query: document, variables: { token: 'identity' } }],
  ]);
  expect(vi.getTimerCount()).toBe(0);
});

it('rejects when one of the two requests fails, even when the other confirms a provider URL', async () => {
  fetchLogout.mockResolvedValueOnce(Response.json({ data: { logout: null } })).mockResolvedValueOnce(confirmed(provider));
  await expect(requestLogout(document, ['refresh', 'identity'])).rejects.toThrow('The server did not confirm the sign-out');
  expect(fetchLogout).toHaveBeenCalledTimes(2);
});

it('aborts the pending requests at the shared five-second deadline', async () => {
  vi.useFakeTimers();
  fetchLogout.mockResolvedValueOnce(confirmed(provider)).mockImplementationOnce(() => new Promise(() => {}));
  const outcome = requestLogout(document, ['refresh', 'identity']);
  const result = expect(outcome).rejects.toThrow('sign-out timed out');
  const firstSignal = fetchLogout.mock.calls[0][1]?.signal;
  const secondSignal = fetchLogout.mock.calls[1][1]?.signal;
  expect(firstSignal).toBe(secondSignal);
  await vi.advanceTimersByTimeAsync(4_999);
  expect(secondSignal?.aborted).toBe(false);
  await vi.advanceTimersByTimeAsync(1);
  expect(secondSignal?.aborted).toBe(true);
  await result;
});

it.each([provider, 'http://127.0.0.1:5556/logout'])('accepts the provider URL %s', async (url) => {
  fetchLogout.mockResolvedValue(confirmed(url));
  await expect(requestLogout(document, ['refresh'])).resolves.toBe(url);
});

it.each(['javascript:alert(1)', 'data:text/html,x', '/login', '//example.com/x', 'invalid', '', null])(
  'drops the provider URL %s',
  async (url) => {
    fetchLogout.mockResolvedValue(confirmed(url));
    await expect(requestLogout(document, ['refresh'])).resolves.toBeNull();
  },
);
