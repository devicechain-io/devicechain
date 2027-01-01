// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: h.gql,
}));
import { GraphQLRequestError, SchemaSkewError } from '@devicechain/client';
import { readSmsPreview } from './sms';

const refused = (type: string, field: string) => {
  const message = `Cannot query field "${field}" on type "${type}".`;
  return new GraphQLRequestError(message, 200, [{ message }]);
};

describe('the SMS preview probe', () => {
  it('hides the feature on old pods with or without schema negotiation', async () => {
    h.gql.mockRejectedValueOnce(refused('Query', 'smsPreview'));
    await expect(readSmsPreview()).resolves.toBeUndefined();
    h.gql.mockRejectedValueOnce(
      new SchemaSkewError('Cannot query field "smsPreview" on type "Query".', 'unsupported', 'notification-management'),
    );
    await expect(readSmsPreview()).resolves.toBeUndefined();
  });

  it('keeps a tenant refusal distinct from a resolver failure', async () => {
    h.gql.mockResolvedValueOnce({ smsPreview: null });
    await expect(readSmsPreview()).resolves.toBeNull();
    const denied = new GraphQLRequestError('smsPreview denied', 403);
    h.gql.mockRejectedValueOnce(denied);
    await expect(readSmsPreview()).rejects.toBe(denied);
  });
});
