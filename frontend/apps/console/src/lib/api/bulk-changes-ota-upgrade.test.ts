// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A firmware rollout against a device-management pod that does not serve the OTA fields yet (a
// rolling upgrade): the pod refuses the whole document, and the console says the rollout is
// unavailable instead of failing with the validator's wording or planning from nothing.
import { beforeEach, describe, expect, it, vi } from 'vitest';
const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: h.gql,
}));
import { GraphQLRequestError } from '@devicechain/client';
import { OTA_KIND, OtaBulkChangeUnavailable, listBulkChangeLines, planBulkChange } from './bulk-changes';

const refused = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);
const request = { kind: OTA_KIND } as Parameters<typeof planBulkChange>[0];

beforeEach(() => h.gql.mockReset());

describe('firmware rollouts on an older pod', () => {
  it('turns the refusal of otaContract into OtaBulkChangeUnavailable', async () => {
    h.gql.mockRejectedValueOnce(refused('Cannot query field "otaContract" on type "BulkChangePlan".'));
    await expect(planBulkChange(request)).rejects.toBeInstanceOf(OtaBulkChangeUnavailable);
  });

  it('turns the refusal of the line references into OtaBulkChangeUnavailable', async () => {
    h.gql.mockRejectedValueOnce(refused('Cannot query field "otaAttemptToken" on type "BulkChangeLine".'));
    await expect(listBulkChangeLines('t', {} as never, OTA_KIND)).rejects.toBeInstanceOf(OtaBulkChangeUnavailable);
  });

  it('lets any other failure through unchanged (a refusal that merely names the field is not one)', async () => {
    const other = refused('permission denied for otaContract');
    h.gql.mockRejectedValueOnce(other);
    await expect(planBulkChange(request)).rejects.toBe(other);
  });

  it('does not touch the ordinary plan path', async () => {
    h.gql.mockResolvedValue({ planBulkChange: { admittedCount: 1 } });
    const plan = await planBulkChange({ kind: 'attribute.set' } as never);
    expect(plan).toMatchObject({ admittedCount: 1, otaContract: null });
  });
});
