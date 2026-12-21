// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { beforeEach, expect, it, vi } from 'vitest';

vi.mock('@devicechain/client', () => ({ gql: vi.fn() }));
const query = vi.mocked(gql);
const window = { startTime: '2026-01-01T00:00:00Z', endTime: '2026-01-02T00:00:00Z' };
const at = (index: number) => new Date(Date.parse(window.startTime) + index * 1000).toISOString();
const ids = Array.from({ length: 1000 }, (_, i) => 1000 - i);
const alarms = (page: number[]) => page.map((id) => ({
  token: String(id), originatorType: 'device', originatorToken: 'pump', raisedTime: at(id),
}));
const edges = (page: number[]) => page.map((id) => ({ occurredTime: at(id), state: 'CONNECTED' }));

const cases = [
  {
    name: 'alarms',
    read: async () => (await import('./incident-reads')).readAlarmCycles,
    result: alarms,
    expected: alarms,
  },
  {
    name: 'stateChangeEvents',
    read: async () => (await import('./incident-reads')).readPresenceTransitions,
    result: (page: number[]) => edges(page).map((edge) => ({ ...edge, deviceToken: 'pump' })),
    expected: edges,
  },
];

beforeEach(() => {
  vi.resetModules();
  query.mockReset();
});

it.each(cases)('$name keeps every original row through a shifting live window', async ({ name, read, result, expected }) => {
  let ordered = ids;
  query.mockImplementation(async (_area, doc, variables) => {
    const { after, criteria } = variables as { after?: string; criteria: { pageNumber: number; pageSize: number } };
    const { pageNumber, pageSize } = criteria;
    const start = after ? ordered.indexOf(Number(after.slice(1))) + 1 : (pageNumber - 1) * pageSize;
    const page = ordered.slice(start, start + pageSize);
    const hasMore = start + page.length < ordered.length;
    const response = { results: result(page), pagination: { hasMore, totalRecords: ordered.length } };
    ordered = [1001, ...ids];
    return { [name]: String(doc).includes('endCursor') ? { ...response, endCursor: page.length ? `c${page[page.length - 1]}` : null } : response };
  });

  const loaded = await (await read())('pump', window);
  expect(loaded.rows).toHaveLength(ids.length);
  expect(loaded.rows).toEqual(expected(ids));
  expect(loaded.truncated).toBe(false);
  expect(query).toHaveBeenCalledTimes(5);
});

it.each(cases)('$name restarts offset paging when a continuation reaches an old pod', async ({ name, read, result, expected }) => {
  const offsetPages: number[] = [];
  const cursors: string[] = [];
  const replacement = [1001, ...ids.slice(0, 200)];
  query.mockImplementation(async (_area, doc, variables) => {
    const { after, criteria } = variables as { after?: string; criteria: { pageNumber: number; pageSize: number } };
    if (String(doc).includes('endCursor')) {
      cursors.push(after!);
      if (after) throw Object.assign(new Error('GraphQL validation failed'), { errors: [
        { message: `Unknown argument "after" on field "Query.${name}".` },
      ] });
      return { [name]: { results: result(ids.slice(0, 200)), endCursor: 'first-page', pagination: { hasMore: true } } };
    }
    offsetPages.push(criteria.pageNumber);
    const start = (criteria.pageNumber - 1) * criteria.pageSize;
    const page = replacement.slice(start, start + criteria.pageSize);
    return { [name]: { results: result(page), pagination: { hasMore: start + page.length < replacement.length, totalRecords: replacement.length } } };
  });

  const loaded = await (await read())('pump', window);
  expect(cursors).toEqual(['', 'first-page']);
  expect(offsetPages).toEqual([1, 2]);
  expect(loaded).toEqual({ rows: expected(replacement), truncated: false });
});

it.each(cases)('$name restarts offset paging from page one when the first request names a field the old pod lacks', async ({ name, read, result, expected }) => {
  const message = name === 'alarms'
    ? 'Cannot query field "hasMore" on type "SearchResultsPagination".'
    : 'Cannot query field "endCursor" on type "StateChangeEventSearchResults".';
  const offsetPages: number[] = [];
  query.mockImplementation(async (_area, doc, variables) => {
    if (String(doc).includes('endCursor')) throw Object.assign(new Error('GraphQL validation failed'), { errors: [{ message }] });
    const { criteria } = variables as { criteria: { pageNumber: number } };
    offsetPages.push(criteria.pageNumber);
    return { [name]: { results: result(ids.slice(0, 3)), pagination: { hasMore: false, totalRecords: 3 } } };
  });
  const loaded = await (await read())('pump', window);
  expect(offsetPages).toEqual([1]);
  expect(loaded).toEqual({ rows: expected(ids.slice(0, 3)), truncated: false });
});

it.each(cases)('$name follows hasMore, not the cursor: an end cursor on the last page ends the read', async ({ name, read, result, expected }) => {
  query.mockImplementation(async () => ({
    [name]: { results: result(ids.slice(0, 2)), endCursor: 'last-row', pagination: { hasMore: false } },
  }));
  const loaded = await (await read())('pump', window);
  expect(query).toHaveBeenCalledTimes(1);
  expect(loaded).toEqual({ rows: expected(ids.slice(0, 2)), truncated: false });
});
