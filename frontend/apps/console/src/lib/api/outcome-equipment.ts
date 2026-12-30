// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The equipment limits an outcome intent (Preview) needs: declared on a device profile's draft, frozen into
// its published versions, and read from the version a device uses now. Also the device groups that can name
// that one device, since an outcome intent addresses its device through a published group version.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/outcome-runs';
import type { OutcomeDeviceQuery, OutcomeGroupMembersQuery, ProfileOutcomeQuery } from '@/gql/outcome-runs/graphql';
import { listDeviceGroupTargets, type DeviceGroupTarget } from './device-management';
import { servedAfterUpgrade, unservedField } from './rolling-upgrade';

export type ProfileOutcome = ProfileOutcomeQuery['deviceProfilesByToken'][number];
export type OutcomeDevice = OutcomeDeviceQuery['devicesByToken'][number];

const PROFILE = graphql(`
  query ProfileOutcome($tokens: [String!]!) {
    deviceProfilesByToken(tokens: $tokens) {
      token
      outcome
      configurationDeclaration { key valueType }
      activeProfileVersion { version outcome }
    }
  }
`);
/** The limits on the draft and in the active version. Null when no profile has the token. */
export async function getProfileOutcome(token: string): Promise<ProfileOutcome | null> {
  const data = await servedAfterUpgrade(unservedField('DeviceProfile', 'outcome'), () => gql('device-management', PROFILE, { tokens: [token] }));
  return data.deviceProfilesByToken[0] ?? null;
}

const SET = graphql(`
  mutation SetDeviceProfileOutcome($token: String!, $declaration: String!) {
    setDeviceProfileOutcome(token: $token, declaration: $declaration) { outcome }
  }
`);
export async function setProfileOutcome(token: string, declaration: string) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'setDeviceProfileOutcome'),
    () => gql('device-management', SET, { token, declaration }))).setDeviceProfileOutcome;
}

const CLEAR = graphql(`
  mutation ClearDeviceProfileOutcome($token: String!) {
    clearDeviceProfileOutcome(token: $token) { outcome }
  }
`);
export async function clearProfileOutcome(token: string) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'clearDeviceProfileOutcome'),
    () => gql('device-management', CLEAR, { token }))).clearDeviceProfileOutcome;
}

const DEVICE = graphql(`
  query OutcomeDevice($tokens: [String!]!) {
    devicesByToken(tokens: $tokens) {
      token
      deviceType { profile { token name activeProfileVersion { version outcome } } }
    }
  }
`);
/** The limits in the profile version this device uses now. Null when no device has the token. */
export async function getOutcomeDevice(token: string): Promise<OutcomeDevice | null> {
  const data = await servedAfterUpgrade(unservedField('DeviceProfileVersion', 'outcome'), () => gql('device-management', DEVICE, { tokens: [token] }));
  return data.devicesByToken[0] ?? null;
}

const MEMBERS = graphql(`
  query OutcomeGroupMembers($tokens: [String!]!) {
    entityGroupsByToken(tokens: $tokens) {
      token
      members(pagination: { pageNumber: 1, pageSize: 2 }) { results { token } }
    }
  }
`);
const BATCH = 25;
const MAX_BATCHES = 8;
export interface OutcomeGroups {
  /** Published groups that hold this device and no other. */
  matching: DeviceGroupTarget[];
  /** Every published group with a condition, to choose from by hand when not all were looked into. */
  published: DeviceGroupTarget[];
  limited: boolean;
}
/**
 * The published groups holding only this device. Members are read a batch of groups at a time, up to a bound.
 * This is a suggestion: they are the members of the group as it is edited now, and the check decides.
 */
export async function findOutcomeGroups(deviceToken: string): Promise<OutcomeGroups> {
  const published = (await listDeviceGroupTargets()).filter(group => group.membershipMode === 'dynamic' && group.activeVersion != null);
  const only = new Set<string>();
  const read = published.slice(0, BATCH * MAX_BATCHES);
  for (let from = 0; from < read.length; from += BATCH) {
    const data: OutcomeGroupMembersQuery = await gql('device-management', MEMBERS, { tokens: read.slice(from, from + BATCH).map(group => group.token) });
    for (const { token, members } of data.entityGroupsByToken) {
      if (members.results.length === 1 && members.results[0].token === deviceToken) only.add(token);
    }
  }
  return { matching: published.filter(group => only.has(group.token)), published, limited: read.length < published.length };
}
