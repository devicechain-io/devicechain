// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Tenant and tier revisions during a rolling upgrade. A v1.16 user-management pod serves no
// `revision`, `expectedRevision` or `expectedOrder` and refuses a whole document that names one.
// On exactly that refusal each operation is sent again as its older twin; any other error is
// the caller's, never a reason to drop the precondition.

import { beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';

const gql = vi.fn();
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  gql: (...a: unknown[]) => gql(...a),
}));

import { listTenants, reorderTenantTiers, updateTenant, updateTenantTier } from './admin';

function refusal(message: string) {
  return new GraphQLRequestError(message, 200, [{ message }]);
}

beforeEach(() => {
  gql.mockReset();
});

describe('tenant and tier revisions against an older user-management', () => {
  it('reads the list without revisions on an old pod, marking each revision unknown', async () => {
    gql
      .mockRejectedValueOnce(refusal('Cannot query field "revision" on type "AdminTenant".'))
      .mockResolvedValueOnce({ tenants: [{ id: '1', token: 'acme' }] });
    const tenants = await listTenants();
    expect(tenants).toEqual([{ id: '1', token: 'acme', revision: '' }]);
    expect(String(gql.mock.calls[0][1])).toContain('revision');
    expect(String(gql.mock.calls[1][1])).toContain('TenantsBeforeRevision');
  });

  it('retries an update as the older twin WITHOUT expectedRevision, which an old pod cannot check', async () => {
    gql
      .mockRejectedValueOnce(refusal('Cannot query field "revision" on type "AdminTenant".'))
      .mockResolvedValueOnce({ updateTenant: { id: '1', token: 'acme' } });
    const saved = await updateTenant('acme', { expectedRevision: '1:4', name: 'Acme' });
    expect(saved.revision).toBe('');
    const [, doc, vars] = gql.mock.calls[1];
    expect(String(doc)).toContain('UpdateTenantBeforeRevision');
    expect(vars).toEqual({ token: 'acme', request: { name: 'Acme' } });
  });

  it('falls back for a tier update refused on the input field too', async () => {
    gql
      .mockRejectedValueOnce(refusal('Field "expectedRevision" is not defined by type "AdminTenantTierUpdateRequest".'))
      .mockResolvedValueOnce({ updateTenantTier: { id: '2', token: 'gold' } });
    await updateTenantTier('gold', { expectedRevision: '2:1', name: 'Gold' });
    expect(gql.mock.calls[1][2]).toEqual({ token: 'gold', request: { name: 'Gold' } });
  });

  it('reorders without expectedOrder on an old pod', async () => {
    gql
      .mockRejectedValueOnce(refusal('Unknown argument "expectedOrder" on field "Mutation.reorderTenantTiers".'))
      .mockResolvedValueOnce({ reorderTenantTiers: [] });
    await reorderTenantTiers(['b', 'a'], ['a', 'b']);
    const [, doc, vars] = gql.mock.calls[1];
    expect(String(doc)).toContain('ReorderTenantTiersBeforeExpectedOrder');
    expect(vars).toEqual({ orderedTokens: ['b', 'a'] });
  });

  it('never retries on any other error: a CONFLICT stays a CONFLICT', async () => {
    const message = 'the catalog changed while you were editing';
    const conflict = new GraphQLRequestError(message, 200, [{ message, extensions: { code: 'CONFLICT' } }]);
    gql.mockRejectedValueOnce(conflict);
    await expect(updateTenant('acme', { expectedRevision: '1:4', name: 'Acme' })).rejects.toBe(conflict);
    expect(gql).toHaveBeenCalledTimes(1);
  });
});
