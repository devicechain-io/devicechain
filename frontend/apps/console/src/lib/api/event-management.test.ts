// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: gqlMock,
}));

const opts = { deviceToken: 'dev-1', pageNumber: 2, pageSize: 10 };
beforeEach(() => {
  vi.resetModules();
  gqlMock.mockReset();
});
afterEach(() => vi.restoreAllMocks());

it('recovers count-free pagination for both lists after their shared retry window', async () => {
  const clock = vi.spyOn(Date, 'now').mockReturnValue(1_000);
  vi.spyOn(Math, 'random').mockReturnValue(0.5);
  const api = await import('./event-management');
  const message = 'Cannot query field "hasMore" on type "SearchResultsPagination".';
  const legacy = { results: [], pagination: { pageEnd: 20, totalRecords: 21 } };
  const modern = { results: [], pagination: { totalRecords: null, hasMore: false } };
  gqlMock.mockRejectedValueOnce(new GraphQLRequestError(message, 200, [{ message }]))
    .mockResolvedValueOnce({ events: legacy })
    .mockResolvedValueOnce({ stateChangeEvents: legacy })
    .mockResolvedValueOnce({ stateChangeEvents: modern })
    .mockResolvedValueOnce({ events: modern });

  expect((await api.listEvents(opts)).pagination.hasMore).toBe(true);
  expect((await api.listPresenceTransitions(opts)).pagination.hasMore).toBe(true);
  clock.mockReturnValue(61_000);
  expect(await api.listPresenceTransitions(opts)).toEqual(modern);
  expect(await api.listEvents(opts)).toEqual(modern);
  expect(gqlMock.mock.calls.map((call) => call[2].criteria.includeTotal)).toEqual([false, undefined, undefined, false, false]);
});

describe.each([
  ['listEvents', 'events', 'listPresenceTransitions', 'stateChangeEvents'],
  ['listPresenceTransitions', 'stateChangeEvents', 'listEvents', 'events'],
] as const)('%s', (method, field, otherMethod, otherField) => {
  it('requests no total and preserves the server hasMore', async () => {
    const api = await import('./event-management');
    const page = { results: [], pagination: { totalRecords: null, hasMore: true } };
    gqlMock.mockResolvedValue({ [field]: page });
    expect(await api[method](opts)).toEqual(page);
    expect(gqlMock.mock.calls[0][2]).toEqual({ criteria: { ...opts, includeTotal: false } });
    expect(String(gqlMock.mock.calls[0][1])).toMatch(/hasMore/);
    expect(String(gqlMock.mock.calls[0][1])).toMatch(/totalRecords/);
  });

  it.each([
    'Variable "criteria" has invalid value.\nField "includeTotal" is not defined by type "EventSearchCriteria".',
    'Cannot query field "hasMore" on type "SearchResultsPagination".',
  ])('remembers the legacy documents after %s', async (message) => {
    const api = await import('./event-management');
    const page = { results: [], pagination: { pageEnd: 20, totalRecords: 21 } };
    gqlMock.mockRejectedValueOnce(new GraphQLRequestError(message, 200, [{ message }]))
      .mockResolvedValueOnce({ [field]: page })
      .mockResolvedValueOnce({ [field]: { ...page, pagination: { pageEnd: 21, totalRecords: 21 } } })
      .mockResolvedValueOnce({ [otherField]: page });
    expect((await api[method](opts)).pagination.hasMore).toBe(true);
    expect((await api[method](opts)).pagination.hasMore).toBe(false);
    expect((await api[otherMethod](opts)).pagination.hasMore).toBe(true);
    expect(gqlMock).toHaveBeenCalledTimes(4);
    for (const call of gqlMock.mock.calls.slice(1)) {
      expect(call[2]).toEqual({ criteria: opts });
      expect(String(call[1])).not.toMatch(/hasMore|includeTotal/);
      expect(String(call[1])).toMatch(/pageEnd/);
      expect(String(call[1])).toMatch(/totalRecords/);
    }
  });

  it('also checks GraphQL messages after the first one', async () => {
    const api = await import('./event-management');
    gqlMock.mockRejectedValueOnce(new GraphQLRequestError('Validation failed', 200, [
      { message: 'Validation failed' }, { message: 'Cannot query field "hasMore" on type "SearchResultsPagination".' },
    ])).mockResolvedValueOnce({ [field]: { results: [], pagination: { pageEnd: 0, totalRecords: 0 } } });
    expect((await api[method](opts)).pagination.hasMore).toBe(false);
    expect(gqlMock).toHaveBeenCalledTimes(2);
  });

  it.each([
    new GraphQLRequestError('Forbidden', 200, [{ message: 'Forbidden' }]),
    // Errors that merely NAME a new field are not the refusal of it.
    new GraphQLRequestError('includeTotal', 200, [{ message: 'reading includeTotal failed: permission denied' }]),
    new GraphQLRequestError('hasMore', 200, [{ message: 'resolver hasMore: timeout' }]),
    new GraphQLRequestError('hasMore network failure', 0),
    new Error('Unrelated failure'),
  ])('propagates unrelated errors without retrying', async (error) => {
    const api = await import('./event-management');
    gqlMock.mockRejectedValue(error);
    await expect(api[method](opts)).rejects.toBe(error);
    expect(gqlMock).toHaveBeenCalledTimes(1);
  });

  it('does not retry a failed legacy request', async () => {
    const api = await import('./event-management');
    const message = 'Variable "criteria" has invalid value.\nField "includeTotal" is not defined by type "EventSearchCriteria".';
    const error = new GraphQLRequestError(message, 200, [{ message }]);
    gqlMock.mockRejectedValue(error);
    await expect(api[method](opts)).rejects.toBe(error);
    expect(gqlMock).toHaveBeenCalledTimes(2);
  });
});

describe('listEvents filters', () => {
  it('sends every filter given, and none that was not', async () => {
    const api = await import('./event-management');
    const page = { results: [], pagination: { totalRecords: null, hasMore: false } };
    gqlMock.mockResolvedValue({ events: page });
    await api.listEvents({
      pageNumber: 3,
      pageSize: 25,
      deviceToken: 'dev-1',
      eventTypes: [1, 3],
      startTime: '2026-11-30T00:00:00.000Z',
      endTime: '2026-12-01T00:00:00.000Z',
      anchor: { type: 'area', token: 'north' },
    });
    expect(gqlMock.mock.calls[0][2]).toEqual({
      criteria: {
        pageNumber: 3,
        pageSize: 25,
        deviceToken: 'dev-1',
        eventTypes: [1, 3],
        startTime: '2026-11-30T00:00:00.000Z',
        endTime: '2026-12-01T00:00:00.000Z',
        anchor: { type: 'area', token: 'north' },
        includeTotal: false,
      },
    });
    await api.listEvents({ pageNumber: 1, pageSize: 25, eventTypes: [] });
    expect(Object.keys((gqlMock.mock.calls[1][2] as { criteria: object }).criteria).sort())
      .toEqual(['includeTotal', 'pageNumber', 'pageSize']);
  });

  it('keeps the filters on the legacy document too', async () => {
    const api = await import('./event-management');
    const message = 'Cannot query field "hasMore" on type "SearchResultsPagination".';
    gqlMock.mockRejectedValueOnce(new GraphQLRequestError(message, 200, [{ message }]))
      .mockResolvedValueOnce({ events: { results: [], pagination: { pageStart: 26, pageEnd: 50, totalRecords: 51 } } });
    const got = await api.listEvents({ pageNumber: 2, pageSize: 25, eventTypes: [3], anchor: { type: 'group', token: 'g' } });
    expect(gqlMock.mock.calls[1][2]).toEqual({
      criteria: { pageNumber: 2, pageSize: 25, eventTypes: [3], anchor: { type: 'group', token: 'g' } },
    });
    expect(got.pagination).toMatchObject({ pageStart: 26, pageEnd: 50, hasMore: true });
  });
});
