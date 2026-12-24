// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, describe, expect, it, vi } from 'vitest';
import { gql } from '@devicechain/client';
import { getIdentityMembershipNames } from './user-management';

vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: vi.fn(),
}));

afterEach(() => vi.mocked(gql).mockReset());

describe('getIdentityMembershipNames', () => {
  it('maps tenant IDs to the names the server sent and skips unnamed tenants', async () => {
    vi.mocked(gql).mockResolvedValue({
      identityMemberships: [{ tenant: 'a', tenantName: 'Acme' }, { tenant: 'b', tenantName: null }],
    });
    expect(await getIdentityMembershipNames('token')).toEqual({ a: 'Acme' });
  });

  it('returns no names, and does not throw, when the server refuses the read', async () => {
    vi.mocked(gql).mockRejectedValue(new Error('Cannot query field "tenantName"'));
    expect(await getIdentityMembershipNames('token')).toEqual({});
  });
});
