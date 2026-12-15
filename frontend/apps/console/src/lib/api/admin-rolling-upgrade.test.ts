// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Tenant and tier edits against a v1.16 user-management pod mid-upgrade: that pod serves no
// revision, takes no expectedRevision or expectedOrder, and refuses a document naming them.
import { beforeEach, describe, expect, it, vi } from 'vitest';
const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: h.gql,
}));
import { GraphQLRequestError } from '@devicechain/client';
import {
  createTenant,
  createTenantTier,
  listTenantTierCatalog,
  listTenants,
  reorderTenantTiers,
  setTenantEnabled,
  updateTenant,
  updateTenantTier,
} from './admin';

const refused = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);
const tenantRefusal = refused('Cannot query field "revision" on type "AdminTenant".');
const tierRefusal = refused('Cannot query field "revision" on type "AdminTenantTier".');
const docOf = (call: number) => String(h.gql.mock.calls[call][1]);
const varsOf = (call: number) => h.gql.mock.calls[call][2];

beforeEach(() => {
  h.gql.mockReset();
});

describe('tenant and tier revisions against an older user-management', () => {
  it('reads tenants without a revision and marks them unrevised', async () => {
    h.gql.mockRejectedValueOnce(tenantRefusal).mockResolvedValueOnce({ tenants: [{ id: '1', token: 'acme' }] });
    expect(await listTenants()).toEqual([{ id: '1', token: 'acme', revision: '' }]);
    expect(docOf(0)).toContain('query Tenants ');
    expect(docOf(1)).toContain('query TenantsWithoutRevision');
    expect(docOf(1)).not.toMatch(/\brevision\b/);
  });

  it('reads the tier catalog without a revision', async () => {
    h.gql.mockRejectedValueOnce(tierRefusal).mockResolvedValueOnce({ tenantTiers: [{ id: '2', token: 'gold' }] });
    expect(await listTenantTierCatalog()).toEqual([{ id: '2', token: 'gold', revision: '' }]);
    expect(docOf(1)).toContain('query TenantTierCatalogWithoutRevision');
  });

  it('retries a tenant update without the expected revision the old pod refuses', async () => {
    h.gql
      .mockRejectedValueOnce(refused('Field "expectedRevision" is not defined by type "AdminTenantUpdateRequest".'))
      .mockResolvedValueOnce({ updateTenant: { id: '1', token: 'acme', name: 'New' } });
    const saved = await updateTenant('acme', { expectedRevision: '1:3', name: 'New' });
    expect(saved.revision).toBe('');
    expect(varsOf(0)).toEqual({ token: 'acme', request: { expectedRevision: '1:3', name: 'New' } });
    expect(docOf(1)).toContain('mutation UpdateTenantWithoutRevision');
    expect(varsOf(1)).toEqual({ token: 'acme', request: { name: 'New' } });
  });

  it('retries a tier update without the expected revision', async () => {
    h.gql.mockRejectedValueOnce(tierRefusal).mockResolvedValueOnce({ updateTenantTier: { id: '2', token: 'gold' } });
    await updateTenantTier('gold', { expectedRevision: '2:1', name: 'Gold' });
    expect(docOf(1)).toContain('mutation UpdateTenantTierWithoutRevision');
    expect(varsOf(1)).toEqual({ token: 'gold', request: { name: 'Gold' } });
  });

  it('never asks a newer pod to match a revision an older pod could not serve', async () => {
    h.gql.mockResolvedValue({ updateTenant: { id: '1', token: 'acme', revision: '1:4' } });
    await updateTenant('acme', { expectedRevision: '', name: 'New' });
    expect(h.gql).toHaveBeenCalledTimes(1);
    expect(varsOf(0)).toEqual({ token: 'acme', request: { name: 'New' } });
  });

  it('retries create and enable in the older shape', async () => {
    h.gql.mockRejectedValueOnce(tenantRefusal).mockResolvedValueOnce({ createTenant: { token: 'acme' } });
    expect((await createTenant({} as Parameters<typeof createTenant>[0])).revision).toBe('');
    expect(docOf(1)).toContain('mutation CreateTenantWithoutRevision');
    h.gql.mockReset();
    h.gql.mockRejectedValueOnce(tenantRefusal).mockResolvedValueOnce({ setTenantEnabled: { token: 'acme' } });
    expect((await setTenantEnabled('acme', false)).revision).toBe('');
    expect(docOf(1)).toContain('mutation SetTenantEnabledWithoutRevision');
    h.gql.mockReset();
    h.gql.mockRejectedValueOnce(tierRefusal).mockResolvedValueOnce({ createTenantTier: { token: 'gold' } });
    expect((await createTenantTier({ token: 'gold' } as Parameters<typeof createTenantTier>[0])).revision).toBe('');
    expect(docOf(1)).toContain('mutation CreateTenantTierWithoutRevision');
  });

  it('retries a reorder without the expected order', async () => {
    h.gql
      .mockRejectedValueOnce(refused('Unknown argument "expectedOrder" on field "Mutation.reorderTenantTiers".'))
      .mockResolvedValueOnce({ reorderTenantTiers: [] });
    await reorderTenantTiers(['b', 'a'], ['a', 'b']);
    expect(docOf(1)).toContain('mutation ReorderTenantTiersWithoutExpectedOrder');
    expect(varsOf(1)).toEqual({ orderedTokens: ['b', 'a'] });
  });

  it('does not retry a conflict or any other error', async () => {
    const conflict = new GraphQLRequestError('the catalog changed while you were editing', 200, [
      { message: 'the catalog changed while you were editing', extensions: { code: 'CONFLICT' } },
    ]);
    h.gql.mockRejectedValueOnce(conflict);
    await expect(updateTenant('acme', { expectedRevision: '1:3', name: 'New' })).rejects.toBe(conflict);
    expect(h.gql).toHaveBeenCalledTimes(1);
  });
});
