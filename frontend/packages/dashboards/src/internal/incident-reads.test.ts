// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { buildSchema, parse, validate } from 'graphql';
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
    // The fields these documents use from the v1.18 device-management schema.
    legacySDL: `
      type Query { alarms(criteria: AlarmSearchCriteria!): AlarmSearchResults! }
      input AlarmSearchCriteria {
        pageNumber: Int!, pageSize: Int!, originatorType: String, originatorToken: String,
        startTime: String, endTime: String
      }
      type AlarmSearchResults { results: [Alarm!]!, pagination: SearchResultsPagination! }
      type SearchResultsPagination { totalRecords: Int }
      type Alarm {
        token: String!, originatorType: String!, originatorToken: String, alarmKey: String!,
        metricKey: String!, state: String!, acknowledged: Boolean!, severity: String!,
        raisedTime: String, clearedTime: String, acknowledgedTime: String, acknowledgedBy: String,
        lastValue: Float
      }
    `,
    read: async () => (await import('./incident-reads')).readAlarmCycles,
    result: alarms,
    expected: alarms,
  },
  {
    name: 'stateChangeEvents',
    // Presence already exposed hasMore for count-free offset reads in v1.18.
    legacySDL: `
      type Query { stateChangeEvents(criteria: EventSearchCriteria!): StateChangeEventSearchResults! }
      input EventSearchCriteria {
        pageNumber: Int!, pageSize: Int!, deviceToken: String, startTime: String, endTime: String,
        includeTotal: Boolean
      }
      type StateChangeEventSearchResults { results: [StateChangeEvent!]!, pagination: SearchResultsPagination! }
      type SearchResultsPagination { hasMore: Boolean }
      type StateChangeEvent { deviceToken: String!, occurredTime: String, state: String! }
    `,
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

it.each(cases)('$name preserves all original rows when an insert arrives during the v1.18 offset restart', async ({ name, legacySDL, read, result, expected }) => {
  const previousSchema = buildSchema(legacySDL);
  const offsetPages: number[] = [];
  const cursors: string[] = [];
  let ordered = ids;
  query.mockImplementation(async (_area, doc, variables) => {
    const { after, criteria } = variables as { after?: string; criteria: { pageNumber: number; pageSize: number; endTime: string } };
    if (after !== undefined) {
      cursors.push(after);
      if (!after) {
        return { [name]: { results: result(ids.slice(0, 200)), endCursor: 'first-page', pagination: { hasMore: true } } };
      }
      const errors = validate(previousSchema, parse(String(doc)));
      expect(errors.some(({ message }) => message.includes('Unknown argument "after"'))).toBe(true);
      throw Object.assign(new Error('GraphQL validation failed'), { errors });
    }
    expect(validate(previousSchema, parse(String(doc)))).toEqual([]);
    offsetPages.push(criteria.pageNumber);
    const matching = ordered.filter((id) => Date.parse(at(id)) <= Date.parse(criteria.endTime));
    const start = (criteria.pageNumber - 1) * criteria.pageSize;
    const page = matching.slice(start, start + criteria.pageSize);
    if (criteria.pageNumber === 1) ordered = [1001, ...ids];
    return { [name]: { results: result(page), pagination: { hasMore: start + page.length < matching.length, totalRecords: matching.length } } };
  });

  const loaded = await (await read())('pump', window);
  expect(cursors).toEqual(name === 'alarms' ? ['', 'first-page', 'first-page'] : ['', 'first-page']);
  expect(offsetPages).toEqual([1, 2, 3, 4, 5]);
  expect(loaded.rows.map((row) => 'token' in row ? row.token : row.occurredTime)).toContain(name === 'alarms' ? '1' : at(1));
  expect(loaded).toEqual({ rows: expected(ids), truncated: false });
});

it('keeps the last observed version when a backdated re-raise repeats an alarm token', async () => {
  const [first, boundary] = alarms([30, 20]);
  const reraised = { ...first, raisedTime: at(10) };
  query.mockResolvedValueOnce({ alarms: {
    results: [first, boundary], endCursor: 'first-page', pagination: { hasMore: true },
  } }).mockResolvedValueOnce({ alarms: {
    results: [reraised], endCursor: 'last-page', pagination: { hasMore: false },
  } });
  const { readAlarmCycles } = await import('./incident-reads');
  const { rows, truncated } = await readAlarmCycles('pump', window);
  expect(rows.filter(({ token }) => token === first.token)).toEqual([reraised]);
  expect(rows).toHaveLength(2);
  expect(truncated).toBe(false);
});

for (const error of [
  { message: 'forbidden', extensions: { code: 'FORBIDDEN' } },
  { message: 'invalid after cursor' },
]) {
  it.each(cases)(`$name propagates ${error.message} from a continuation without retrying in offset mode`, async ({ name, read, result }) => {
    const failure = Object.assign(new Error('GraphQL execution failed'), { errors: [{ ...error, path: [name] }] });
    query.mockResolvedValueOnce({
      [name]: { results: result(ids.slice(0, 2)), endCursor: 'first-page', pagination: { hasMore: true } },
    }).mockRejectedValueOnce(failure);
    await expect((await read())('pump', window)).rejects.toBe(failure);
    expect(query).toHaveBeenCalledTimes(2);
    expect(query.mock.calls[1][2]).toMatchObject({ after: 'first-page' });
  });
}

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
