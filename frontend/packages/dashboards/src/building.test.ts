// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError, gql, invalidateAuthSession } from '@devicechain/client';
import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@devicechain/client', async (importOriginal) => ({ ...await importOriginal<typeof import('@devicechain/client')>(), gql: vi.fn() }));

import { readBuilding } from './building';
import { DashboardHub } from './hub';
import { SyntheticDataSource } from './synthetic';

const asked = vi.mocked(gql);
const op = (doc: unknown) => /query (\w+)/.exec(String(doc))![1];
const devices = Array.from({ length: 1500 }, (_, i) => ({ token: `d-${i}`, position: null }));
const view = { name: 'House', positionWithheld: false, floors: [{ number: 1, rooms: [{ key: 'k', areaToken: 'lab', outline: [], devices }, { key: 'l', areaToken: null, outline: [], devices: [] }] }] };

let answers: Record<string, (variables: { tokens: string[] }) => unknown>;
beforeEach(() => {
  asked.mockReset();
  answers = {
    DashboardBuildingView: () => ({ buildingView: view }),
    DashboardBuildingsOn: () => ({ buildingsByToken: [] }),
    DashboardAreaNames: () => ({ areasByToken: [{ token: 'lab', name: 'Laboratory' }] }),
    DashboardDeviceNames: ({ tokens }) => ({ devicesByToken: tokens.map((token) => ({ token, name: token === 'd-1' ? ' ' : `Name of ${token}` })) }),
  };
  asked.mockImplementation((async (_area: string, doc: unknown, variables: { tokens: string[] }) => answers[op(doc)](variables)) as never);
});

const refusal = (message: string, code?: string) => () => { throw new GraphQLRequestError(message, 200, [{ message, extensions: code ? { code } : undefined }] as never); };

describe('readBuilding', () => {
  it('names rooms and devices, a thousand at a time, and gives no name where there is none', async () => {
    const read = await readBuilding('hq');
    if (read.status !== 'ready') throw new Error(read.status);
    expect(read.view).toEqual(view);
    expect([...read.areaNames]).toEqual([['lab', 'Laboratory']]);
    expect(read.deviceNames.get('d-1499')).toBe('Name of d-1499');
    expect(read.deviceNames.get('d-1')).toBe('d-1');
    expect(asked.mock.calls.filter(([, doc]) => op(doc) === 'DashboardDeviceNames').map(([, , v]) => (v as { tokens: string[] }).tokens.length)).toEqual([1000, 500]);
  });

  it('names that cannot be read leave the IDs, and the building still shows', async () => {
    answers.DashboardDeviceNames = refusal('forbidden', 'FORBIDDEN');
    const read = await readBuilding('hq');
    expect(read.status === 'ready' && read.deviceNames.size).toBe(0);
  });

  it('every request belongs to the sign-in that asked first', async () => {
    await readBuilding('hq');
    const owns = asked.mock.calls.map(([, , , options]) => options!.ownsSession!);
    expect(owns.map((own) => own())).toEqual(owns.map(() => true));
    invalidateAuthSession();
    expect(owns.map((own) => own())).toEqual(owns.map(() => false));
  });

  it('the live hub asks for the sign-in it was called in, also when that ends while the reader loads', async () => {
    const hub = new DashboardHub({ resolver: { devicesForAnchor: async () => [], deviceExists: async () => true } });
    const read = hub.readBuilding('hq');
    invalidateAuthSession();
    expect((await read).status).toBe('ready');
    expect(asked.mock.calls[0][3]!.ownsSession!()).toBe(false);
  });

  it.each([
    ['unavailable', { DashboardBuildingView: () => ({ buildingView: null }) }],
    ['unavailable', { DashboardBuildingView: () => ({ buildingView: null }), DashboardBuildingsOn: refusal('forbidden', 'FORBIDDEN') }],
    ['off', { DashboardBuildingView: () => ({ buildingView: null }), DashboardBuildingsOn: refusal('off', 'FEATURE_SWITCHED_OFF') }],
    ['forbidden', { DashboardBuildingView: refusal('forbidden', 'FORBIDDEN') }],
    ['unsupported', { DashboardBuildingView: refusal('Cannot query field "buildingView" on type "Query".') }],
  ])('answers %s', async (status, more) => {
    Object.assign(answers, more);
    expect(await readBuilding('hq')).toEqual({ status });
  });

  it('rejects when the read itself failed', async () => {
    answers.DashboardBuildingView = refusal('internal');
    await expect(readBuilding('hq')).rejects.toThrow('internal');
  });

  it('is on the live hub alone: the offline preview has nothing to call', () => {
    expect(new DashboardHub({ resolver: { devicesForAnchor: async () => [], deviceExists: async () => true } }).readBuilding).toBeTypeOf('function');
    expect('readBuilding' in new SyntheticDataSource()).toBe(false);
  });
});
