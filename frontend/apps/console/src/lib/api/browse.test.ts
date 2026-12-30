// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, expect, it, vi } from 'vitest';
const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: h.gql,
}));
import { previewSelector, resolveGroupMembers } from './browse';

const page = { results: [{ id: '1', token: 'a' }, { id: '2', token: 'b' }], pagination: { totalRecords: 2 } };
beforeEach(() => { h.gql.mockReset(); });

it('adds the names of the family asked for to a preview', async () => {
  h.gql.mockResolvedValueOnce({ previewSelector: { valid: true, error: null, members: page } })
    .mockResolvedValueOnce({ assetsByToken: [{ token: 'b', name: 'Boiler' }] });
  const preview = await previewSelector('asset', 'x');
  expect(preview.members?.results.map((m) => m.name)).toEqual([undefined, 'Boiler']);
  expect(h.gql.mock.calls[1][2]).toEqual({ tokens: ['a', 'b'], device: false, asset: true, area: false, customer: false });
});

it('reads no names for a refused selector', async () => {
  h.gql.mockResolvedValueOnce({ previewSelector: { valid: false, error: 'no', members: null } });
  expect(await previewSelector('device', 'x')).toEqual({ valid: false, error: 'no', members: null });
  expect(h.gql).toHaveBeenCalledTimes(1);
});

it('still lists the members of a group when their names cannot be read', async () => {
  h.gql.mockResolvedValueOnce({ entityGroupsByToken: [{ token: 'g', memberType: 'device', members: page }] })
    .mockRejectedValueOnce(new Error('names unavailable'));
  expect(await resolveGroupMembers('g', { pageNumber: 1, pageSize: 100 })).toEqual({ results: page.results, totalRecords: 2 });
});
