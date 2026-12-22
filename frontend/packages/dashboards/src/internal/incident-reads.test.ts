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
      type StateChangeEvent { deviceToken: String!, occurredTime: String, state: String!, sessionId: String! }
    `,
    read: async () => (await import('./incident-reads')).readPresenceTransitions,
    result: (page: number[]) => edges(page).map((edge) => ({ ...edge, deviceToken: 'pump', sessionId: 's1' })),
    expected: edges,
  },
];

beforeEach(() => {
  vi.resetModules();
  query.mockReset();
});

// A small live feed: rows newest first, read by cursor (strictly older than the cursor's time) or by
// offset, with a total for the whole window. `afterFirstPage` mutates the feed once, after the first
// page of the first walk has been served.
interface Row { id: number; time: number; session?: string }
function feed(name: string, initial: Row[], options: { cursor: boolean; afterFirstPage?: (rows: Row[]) => void; totalOffset?: number }) {
  const rows = [...initial];
  const sorted = () => rows.sort((x, y) => y.time - x.time);
  const shape = (row: Row) => name === 'alarms'
    ? { token: String(row.id), originatorType: 'device', originatorToken: 'pump', raisedTime: new Date(row.time).toISOString() }
    : { deviceToken: 'pump', occurredTime: new Date(row.time).toISOString(), state: 'CONNECTED', sessionId: row.session ?? 's1' };
  const calls = { cursor: [] as string[], offset: [] as { pageNumber: number; pageSize: number; endTime: string }[] };
  let mutated = false;
  query.mockImplementation(async (_area, _doc, variables) => {
    const { after, criteria } = variables as { after?: string; criteria: { pageNumber: number; pageSize: number; startTime: string; endTime: string } };
    const lo = Date.parse(criteria.startTime);
    const hi = Date.parse(criteria.endTime);
    let page: Row[];
    let hasMore: boolean;
    let matching: Row[];
    let response: Record<string, unknown>;
    if (after !== undefined) {
      if (!options.cursor) {
        const message = `Unknown argument "after" on field "Query.${name}".`;
        throw Object.assign(new Error('GraphQL validation failed'), { errors: [{ message }] });
      }
      calls.cursor.push(after);
      const below = after ? Number(after.slice(1)) : Infinity;
      matching = sorted().filter((row) => row.time >= lo && row.time <= hi && row.time < below);
      page = matching.slice(0, criteria.pageSize);
      hasMore = page.length < matching.length;
      response = { results: page.map(shape), endCursor: page.length ? `c${page[page.length - 1].time}` : null, pagination: { hasMore } };
    } else {
      calls.offset.push({ pageNumber: criteria.pageNumber, pageSize: criteria.pageSize, endTime: criteria.endTime });
      matching = sorted().filter((row) => row.time >= lo && row.time <= hi);
      const start = (criteria.pageNumber - 1) * criteria.pageSize;
      page = matching.slice(start, start + criteria.pageSize);
      hasMore = start + page.length < matching.length;
      response = { results: page.map(shape), pagination: { hasMore, totalRecords: matching.length + (options.totalOffset ?? 0) } };
    }
    if (!mutated && page.length > 0 && !(after === undefined && criteria.pageSize === 1)) {
      mutated = true;
      options.afterFirstPage?.(rows);
    }
    return { [name]: response };
  });
  return calls;
}
const rowsOf = (count: number): Row[] => Array.from({ length: count }, (_, i) => ({ id: count - i, time: Date.parse(at(count - i)) }));
const identity = (row: unknown) => 'token' in (row as object) ? (row as { token: string }).token : (row as { occurredTime: string }).occurredTime;
const unique = (loaded: { rows: unknown[] }) => new Set(loaded.rows.map(identity)).size;

it.each(cases)('$name: a steady walk makes one total read and does not restart', async ({ name, read }) => {
  const calls = feed(name, rowsOf(600), { cursor: true });
  const loaded = await (await read())('pump', window);
  expect(loaded.rows).toHaveLength(600);
  expect(loaded.truncated).toBe(false);
  expect(calls.cursor).toHaveLength(3);
  expect(calls.offset).toEqual([expect.objectContaining({ pageNumber: 1, pageSize: 1 })]);
});

it.each(cases)('$name: a row inserted inside the walk restarts it once and the second walk is complete', async ({ name, read }) => {
  const calls = feed(name, rowsOf(600), {
    cursor: true,
    // Newer than everything the cursor has already passed, so the running walk never sees it.
    afterFirstPage: (rows) => { rows.push({ id: 601, time: Date.parse(at(601)) }); },
  });
  const loaded = await (await read())('pump', window);
  expect(loaded.rows).toHaveLength(601);
  expect(loaded.truncated).toBe(false);
  expect(calls.cursor).toHaveLength(3 + 4);
  expect(calls.offset).toHaveLength(2);
});

it('re-reads an unread alarm that was re-raised past the cursor, in a second walk', async () => {
  // Page one stops at 10:00; the unread alarm 100 is then re-raised to a time already passed.
  const calls = feed('alarms', rowsOf(450), {
    cursor: true,
    afterFirstPage: (rows) => { rows.find(({ id }) => id === 100)!.time = Date.parse(at(1000)); },
  });
  const { readAlarmCycles } = await import('./incident-reads');
  const loaded = await readAlarmCycles('pump', window);
  expect(unique(loaded)).toBe(450);
  expect(loaded.rows.map((row) => row.token)).toContain('100');
  expect(loaded.truncated).toBe(false);
  expect(calls.cursor.length).toBeGreaterThan(3);
});

it.each(cases)('$name: a total that still differs after the restart is reported as incomplete', async ({ name, read }) => {
  const calls = feed(name, rowsOf(300), { cursor: true, totalOffset: 1 });
  const loaded = await (await read())('pump', window);
  expect(loaded.rows).toHaveLength(300);
  expect(loaded.truncated).toBe(true);
  expect(calls.cursor).toHaveLength(2 + 2);
});

it.each(cases)('$name: hitting the page limit reports truncated without a total read', async ({ name, read }) => {
  const calls = feed(name, rowsOf(1_200), { cursor: true });
  const loaded = await (await read())('pump', window);
  expect(loaded.rows).toHaveLength(1_000);
  expect(loaded.truncated).toBe(true);
  expect(calls.offset).toEqual([]);
});

it.each(cases)('$name: a v1.18 offset walk with an insert inside the ceiling restarts and is complete', async ({ name, read }) => {
  const calls = feed(name, rowsOf(600), {
    cursor: false,
    // Inside the first page's range, so the offset pages shift by one.
    afterFirstPage: (rows) => { rows.push({ id: 700, time: Date.parse(at(550)) + 500 }); },
  });
  const loaded = await (await read())('pump', window);
  expect(unique(loaded)).toBe(601);
  expect(loaded.truncated).toBe(false);
  expect(calls.offset.filter(({ pageSize }) => pageSize === 1)).toHaveLength(2);
});

it('a v1.18 offset walk skips nothing when the newest alarm is re-raised above the pinned ceiling', async () => {
  const calls = feed('alarms', rowsOf(201), {
    cursor: false,
    afterFirstPage: (rows) => { rows.find(({ id }) => id === 201)!.time = Date.parse(at(900)); },
  });
  const { readAlarmCycles } = await import('./incident-reads');
  const loaded = await readAlarmCycles('pump', window);
  expect(unique(loaded)).toBe(201);
  expect(loaded.truncated).toBe(false);
  expect(calls.offset.filter(({ pageSize }) => pageSize === 1)).toHaveLength(2);
});

it('keeps the last observed version when a backdated re-raise repeats an alarm token', async () => {
  const [first, boundary] = alarms([30, 20]);
  const reraised = { ...first, raisedTime: at(10) };
  query.mockResolvedValueOnce({ alarms: {
    results: [first, boundary], endCursor: 'first-page', pagination: { hasMore: true },
  } }).mockResolvedValueOnce({ alarms: {
    results: [reraised], endCursor: 'last-page', pagination: { hasMore: false },
  } }).mockResolvedValueOnce({ alarms: { results: [], pagination: { totalRecords: 2 } } });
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
  expect(offsetPages).toEqual([1, 1]); // the walk, then the total read
  expect(loaded).toEqual({ rows: expected(ids.slice(0, 3)), truncated: false });
});

it.each(cases)('$name follows hasMore, not the cursor: an end cursor on the last page ends the read', async ({ name, read, result, expected }) => {
  query.mockImplementation(async () => ({
    [name]: { results: result(ids.slice(0, 2)), endCursor: 'last-row', pagination: { hasMore: false, totalRecords: 2 } },
  }));
  const loaded = await (await read())('pump', window);
  expect(query).toHaveBeenCalledTimes(2); // the page, then the total read
  expect(loaded).toEqual({ rows: expected(ids.slice(0, 2)), truncated: false });
});

it('presence: two stored rows with one time and state but different sessions are one steady list', async () => {
  const time = Date.parse(at(5));
  const calls = feed('stateChangeEvents', [{ id: 1, time, session: 'a' }, { id: 2, time, session: 'b' }, { id: 3, time: Date.parse(at(4)) }], { cursor: true });
  const loaded = await (await import('./incident-reads')).readPresenceTransitions('pump', window);
  expect(loaded.truncated).toBe(false);
  expect(calls.cursor).toHaveLength(1);
  expect(calls.offset).toHaveLength(1);
  expect(loaded.rows).toHaveLength(2);
});
