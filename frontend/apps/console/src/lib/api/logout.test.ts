// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The console names itself as the app to come back to when the provider signs out.

import { afterEach, expect, it, vi } from 'vitest';
import { logout } from './user-management';

afterEach(() => vi.unstubAllGlobals());

it('requests sign-out with the console return destination', async () => {
  const at = 'https://idp.example.com/logout?client_id=dc';
  const fetchLogout = vi.fn<typeof fetch>().mockResolvedValue(
    Response.json({ data: { logout: { providerSignOutUrl: at } } }),
  );
  vi.stubGlobal('fetch', fetchLogout);
  await expect(logout(['tok'])).resolves.toBe(at);
  const [path, request] = fetchLogout.mock.calls[0];
  expect(path).toBe('/api/user-management/graphql');
  const { query, variables } = JSON.parse(String(request?.body));
  expect(query).toMatch(/logout\(token: \$token, returnTo: CONSOLE\)/);
  expect(variables).toEqual({ token: 'tok' });
});
