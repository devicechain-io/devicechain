// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, expect, it, vi } from 'vitest';

const gql = vi.hoisted(() => vi.fn());
vi.mock('@devicechain/client', async (original) => ({ ...(await original<typeof import('@devicechain/client')>()), gql }));

import { getRoleMappings, setRoleMappings } from './scim-directories';

beforeEach(() => {
  gql.mockReset();
});

const mapping = (tenant: string, group: string) => ({ tenant, group, role: 'viewer', fullAuthority: false });

// The list is saved as a whole for one tenant: another tenant's line must never be among it.
it('reads the mappings of one tenant, from the connection of that protocol', async () => {
  const roleMappings = [mapping('acme', 'G1'), mapping('globex', 'G2')];
  gql.mockResolvedValueOnce({ idpConnection: { roleMappings } }).mockResolvedValueOnce({ samlConnection: { roleMappings } }).mockResolvedValueOnce({ idpConnection: null });
  const g1 = [{ group: 'G1', role: 'viewer', fullAuthority: false }];
  expect(await getRoleMappings('oidc', 'c', 'acme')).toEqual(g1);
  expect(await getRoleMappings('saml', 'c', 'acme')).toEqual(g1);
  expect(await getRoleMappings('oidc', 'c', 'acme')).toEqual([]);
});

it('writes them with the operation of that protocol', async () => {
  gql.mockResolvedValue({});
  const list = [{ group: 'G1', role: 'viewer' }];
  await setRoleMappings('oidc', 'c', 'acme', list, true);
  await setRoleMappings('saml', 'c', 'acme', list, false);
  expect(gql.mock.calls.map(([, doc, vars]) => [/setIdp|setSaml/.exec(String(doc))?.[0], vars])).toEqual([
    ['setIdp', { token: 'c', tenant: 'acme', mappings: list, acknowledgeFullAuthority: true }],
    ['setSaml', { token: 'c', mappings: list, acknowledgeFullAuthority: false }],
  ]);
});
