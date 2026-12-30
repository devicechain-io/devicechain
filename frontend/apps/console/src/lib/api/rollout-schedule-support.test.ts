// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { buildSchema, Kind, parse, print, validate, visit } from 'graphql';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import CURRENT from '../../../../../../backend/services/update-management/graphql/schema.graphql?raw';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: h.gql,
}));
import { GraphQLRequestError } from '@devicechain/client';
import { listDeviceUpdateAssignments } from './device-updates';
import { resetScheduleSupport } from './rollout-schedule-support';
import * as updates from './update-management';

// A pod from before schedules (v2.0): today's schema without the fields v2.1 added. Not the checked-in
// previous-release schema, which serves them as soon as v2.1.0 is the previous release.
const ADDED = ['UpdateRollout.startAt', 'UpdateRollout.window', 'UpdateRollout.waitingUntil',
  'UpdateRolloutTarget.notBefore', 'UpdateAssignment.installWindow'];
const removed: string[] = [];
const BEFORE_SCHEDULES = print(visit(parse(CURRENT), {
  [Kind.OBJECT_TYPE_DEFINITION]: (type) => ({
    ...type,
    fields: type.fields?.filter((field) => {
      const name = `${type.name.value}.${field.name.value}`;
      if (!ADDED.includes(name)) return true;
      removed.push(name);
      return false;
    }),
  }),
}));

// Each pod answers as its validator does: from the schema it serves.
const pod = (sdl: string, sent: string[]) => {
  const schema = buildSchema(sdl);
  return async (_area: string, doc: unknown) => {
    sent.push(String(doc));
    const errors = validate(schema, parse(String(doc))).map(({ message }) => ({ message }));
    if (errors.length) throw new GraphQLRequestError(errors[0].message, 200, errors);
    return new Proxy({}, { get: () => ({ token: 'r1' }) });
  };
};

const page = { pageNumber: 1, pageSize: 10 };
const calls: [string, () => Promise<unknown>][] = [
  ['the rollout list', () => updates.listRollouts(page)],
  ['a rollout', () => updates.getRollout('r1')],
  ['its devices', () => updates.listRolloutTargets('r1', page)],
  ['create', () => updates.createRollout({ token: 'r1', artifactToken: 'a', groupToken: 'g', maxInFlight: 1 })],
  ['start', () => updates.startRollout('r1')],
  ['pause', () => updates.pauseRollout('r1')],
  ['resume', () => updates.resumeRollout({ token: 'r1' })],
  ['promote', () => updates.promoteRollout({ token: 'r1', expectedCohort: 0 })],
  ['resume a halt', () => updates.resumeHaltedRollout({ token: 'r1', haltSequence: 1 })],
  ['abort', () => updates.abortRollout('r1')],
  ["a device's updates", () => listDeviceUpdateAssignments(page)],
  ["a device's updates for a customer user", () => listDeviceUpdateAssignments(page, { scoped: true })],
];

beforeEach(() => {
  h.gql.mockReset();
  resetScheduleSupport();
});

describe('rollout documents on a pod without schedules', () => {
  it('stands in for a pod that serves none of the schedule fields', () => {
    expect([...removed].sort()).toEqual([...ADDED].sort());
  });

  it.each(calls)('%s is answered without the schedule', async (_, call) => {
    const sent: string[] = [];
    h.gql.mockImplementation(pod(BEFORE_SCHEDULES, sent));
    await expect(call()).resolves.toBeTruthy();
    expect(sent).toHaveLength(2);
  });

  it.each(calls)('%s asks a current pod for the schedule, once', async (_, call) => {
    const sent: string[] = [];
    h.gql.mockImplementation(pod(CURRENT, sent));
    await call();
    expect(sent).toHaveLength(1);
    expect(sent[0]).toMatch(/startAt|notBefore|installWindow/);
  });

  it('does not repeat a control that failed for another reason', async () => {
    h.gql.mockRejectedValue(new GraphQLRequestError('denied', 200, [{ message: 'permission denied for startAt' }]));
    await expect(updates.abortRollout('r1')).rejects.toThrow('denied');
    expect(h.gql).toHaveBeenCalledTimes(1);
  });
});
