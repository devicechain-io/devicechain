// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError } from '@devicechain/client';
import { beforeEach, expect, it, vi } from 'vitest';

const gql = vi.hoisted(() => vi.fn());
vi.mock('@devicechain/client', async (original) => ({ ...(await original<object>()), gql }));

import { createChartNotes } from './chart-notes';

const query = { deviceToken: 'pump-1', startTime: '2027-01-01T00:00:00Z', endTime: '2027-01-01T01:00:00Z', pageSize: 30 };
const refusal = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);

beforeEach(() => {
  gql.mockReset();
});

it('reads one page of the board’s notes for the chart’s device and range, with the exact count', async () => {
  const note = { id: 'n1', text: 'pump replaced', startsAt: query.startTime, endsAt: null, deviceToken: null, author: 'op', canEdit: true, canDelete: true };
  gql.mockResolvedValue({ dashboardNotes: { results: [note], canCreate: true, pagination: { totalRecords: 41 } } });
  expect(await createChartNotes('plant').read(query)).toEqual({ notes: [note], total: 41, canCreate: true });
  expect(gql.mock.calls[0][0]).toBe('dashboard-management');
  expect(gql.mock.calls[0][2]).toEqual({
    criteria: { dashboardToken: 'plant', deviceToken: 'pump-1', from: query.startTime, to: query.endTime, pageNumber: 1, pageSize: 30 },
  });
});

it('answers null for a server from before notes, and does not ask it again at once', async () => {
  gql.mockRejectedValue(refusal('Cannot query field "dashboardNotes" on type "Query".'));
  const notes = createChartNotes('plant');
  expect(await notes.read(query)).toBeNull();
  expect(await notes.read(query)).toBeNull();
  expect(gql).toHaveBeenCalledTimes(1);
});

it('passes any other failure on: a failed read must not look like no notes', async () => {
  gql.mockRejectedValue(refusal('the device could not be checked'));
  await expect(createChartNotes('plant').read(query)).rejects.toThrow('could not be checked');
});

it('shows no notes for a board the viewer cannot open', async () => {
  gql.mockResolvedValue({ dashboardNotes: null });
  expect(await createChartNotes('plant').read(query)).toEqual({ notes: [], total: 0, canCreate: false });
});

it('writes to this board, and tells every chart of it, also when the answer was lost', async () => {
  gql.mockResolvedValue({});
  const notes = createChartNotes('plant');
  const changed = vi.fn();
  const stop = notes.subscribe(changed);
  await notes.create({ text: 'pump replaced', startsAt: query.startTime, deviceToken: 'pump-1' });
  await notes.update('n1', { endsAt: null });
  await notes.remove('n1');
  expect(gql.mock.calls.map(([area, doc, vars]) => [area, /(\w+)\(/.exec(String(doc).split('{')[1])![1], vars])).toEqual([
    ['dashboard-management', 'createDashboardNote', { request: { dashboardToken: 'plant', text: 'pump replaced', startsAt: query.startTime, deviceToken: 'pump-1' } }],
    ['dashboard-management', 'updateDashboardNote', { id: 'n1', request: { endsAt: null } }],
    ['dashboard-management', 'deleteDashboardNote', { id: 'n1' }],
  ]);
  expect(changed).toHaveBeenCalledTimes(3);
  gql.mockRejectedValue(new Error('timeout'));
  await expect(notes.remove('n1')).rejects.toThrow('timeout');
  expect(changed).toHaveBeenCalledTimes(4);
  stop();
  await expect(notes.remove('n1')).rejects.toThrow('timeout');
  expect(changed).toHaveBeenCalledTimes(4);
});
