// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError } from '@devicechain/client';
import { beforeEach, expect, it, vi } from 'vitest';

const gql = vi.hoisted(() => vi.fn());
vi.mock('@devicechain/client', async (original) => ({ ...(await original<typeof import('@devicechain/client')>()), gql }));

import { createSamlConnection, getSamlConnection, getSsoPreviews, listSamlConnections } from './saml-connections';

import { isAvailableAfterUpgrade } from './rolling-upgrade';

const refused = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);
beforeEach(() => {
  gql.mockReset();
});

// A pod of the release before serves the page's other queries and must not break it.
it('reads a service that does not know SAML as one where it is off', async () => {
  gql.mockRejectedValueOnce(refused('Cannot query field "ssoPreviews" on type "Query".'));
  expect(await getSsoPreviews()).toEqual({ saml: false, scim: false });
  gql.mockRejectedValueOnce(refused('Cannot query field "samlConnections" on type "Query".'));
  expect(await listSamlConnections()).toEqual([]);
});

it('hides no other failure', async () => {
  gql.mockRejectedValue(refused('missing required authority'));
  await expect(getSsoPreviews()).rejects.toThrow('missing required authority');
  await expect(listSamlConnections()).rejects.toThrow('missing required authority');
});

it('says that everything else is available after the upgrade', async () => {
  const outcome = (run: Promise<unknown>) => run.then(() => null, (err: unknown) => err);
  gql.mockRejectedValue(refused('Cannot query field "samlConnection" on type "Query". Did you mean "idpConnection"?'));
  expect(isAvailableAfterUpgrade(await outcome(getSamlConnection('acme')))).toBe(true);
  gql.mockRejectedValue(refused('Cannot query field "createSamlConnection" on type "Mutation".'));
  const request = { token: 'acme', name: 'Acme', tenant: 'acme', metadata: '<x/>' };
  expect(isAvailableAfterUpgrade(await outcome(createSamlConnection(request)))).toBe(true);
  gql.mockRejectedValue(refused('missing required authority'));
  expect(isAvailableAfterUpgrade(await outcome(createSamlConnection(request)))).toBe(false);
});
