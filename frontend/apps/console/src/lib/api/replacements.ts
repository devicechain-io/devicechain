// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations for the device-replacement lifecycle: binding a new
// physical unit to an existing logical device identity, and reading the
// append-only journal of past swaps.
//
// The two halves sit at DIFFERENT authority levels, and the split is deliberate:
//
//   - `replaceDevice` returns the credential minted for the incoming unit, whose
//     credentialId is the access token itself (shown only on this response), so it
//     needs device:write — exactly like createDeviceCredential.
//   - `deviceReplacements` names credentials only by their entity tokens, so it
//     carries no bearer and reads at device:read. A maintenance history an
//     operator cannot open answers nobody's question.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import { refusedAsUnserved, unservedField } from '@/lib/api/rolling-upgrade';
import type { DeviceReplacementsQuery } from '@/gql/device-management/graphql';

export type DeviceReplacement =
  DeviceReplacementsQuery['deviceReplacements']['results'][number];
export type DeviceReplacementSearchResults = DeviceReplacementsQuery['deviceReplacements'];

const DEVICE_REPLACEMENTS = graphql(`
  query DeviceReplacements($criteria: DeviceReplacementSearchCriteria!) {
    deviceReplacements(criteria: $criteria) {
      results {
        id
        occurredTime
        actor
        reason
        unitIdentifier
        retiredCredentialTokens
        newCredentialToken
        newCredentialType
        guarantee
        confirmationReason
        openUpdates {
          ticket
          podUid
        }
        device {
          id
          token
        }
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

// The same page from a device-management pod of the previous release, which does not record a guarantee.
const DEVICE_REPLACEMENTS_PREVIOUS = graphql(`
  query DeviceReplacementsPrevious($criteria: DeviceReplacementSearchCriteria!) {
    deviceReplacements(criteria: $criteria) {
      results {
        id
        occurredTime
        actor
        reason
        unitIdentifier
        retiredCredentialTokens
        newCredentialToken
        newCredentialType
        device {
          id
          token
        }
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);
const GUARANTEE_REFUSALS = ['guarantee', 'confirmationReason', 'openUpdates'].map((field) =>
  unservedField('DeviceReplacement', field),
);

const REPLACE_DEVICE = graphql(`
  mutation ReplaceDevice($request: DeviceReplaceRequest!) {
    replaceDevice(request: $request) {
      device {
        id
        token
      }
      replacement {
        id
        occurredTime
        actor
        reason
        unitIdentifier
      }
      newCredential {
        id
        token
        credentialType
        credentialId
      }
      retiredCredentialTokens
      sessionsEnded
    }
  }
`);

// The same mutation without sessionsEnded, for a device-management pod of the previous release
// during a rolling upgrade. Such a pod failed the whole mutation when the sessions could not be
// confirmed ended, so any result it returns means they were.
const REPLACE_DEVICE_PREVIOUS = graphql(`
  mutation ReplaceDevicePrevious($request: DeviceReplaceRequest!) {
    replaceDevice(request: $request) {
      device {
        id
        token
      }
      replacement {
        id
        occurredTime
        actor
        reason
        unitIdentifier
      }
      newCredential {
        id
        token
        credentialType
        credentialId
      }
      retiredCredentialTokens
    }
  }
`);
const REPLACE_DEVICE_REFUSALS = [unservedField('DeviceReplaceResult', 'sessionsEnded')];

// A page of a device's replacement history, newest first. Requires device:read.
export async function listDeviceReplacements(
  deviceToken: string,
  opts: { pageNumber: number; pageSize: number },
): Promise<DeviceReplacementSearchResults> {
  const variables = { criteria: { device: deviceToken, ...opts } };
  try {
    return (await gql('device-management', DEVICE_REPLACEMENTS, variables)).deviceReplacements;
  } catch (err) {
    if (!refusedAsUnserved(err, GUARANTEE_REFUSALS)) throw err;
    const page = (await gql('device-management', DEVICE_REPLACEMENTS_PREVIOUS, variables)).deviceReplacements;
    const unrecorded = { guarantee: null, confirmationReason: null, openUpdates: null };
    return { ...page, results: page.results.map((r) => ({ ...r, ...unrecorded })) };
  }
}

// What the console can say about a swap. Deliberately narrower than the mutation
// input: the identity fields are absent from the API's own request shape, so there
// is nothing here to omit — the console cannot move a device's token, external id
// or type through a replacement because the server has no field for it.
export interface ReplaceDeviceRequest {
  deviceToken: string;
  credentialType?: string | null;
  credentialId?: string | null;
  credentialValue?: string | null;
  reason?: string | null;
  unitIdentifier?: string | null;
  // Accepts what a refusal said the server cannot exclude about the old unit. An older pod refuses it.
  confirmation?: { reason: string } | null;
}

// Bind a new physical unit to an existing device identity. Requires device:write.
//
// The returned newCredential is the ONLY time the incoming unit's material is
// readable, so the caller must show it once: the platform stores an access token only
// as a digest, and the journal stores the credential's entity token, not its id.
export async function replaceDevice(request: ReplaceDeviceRequest) {
  try {
    const data = await gql('device-management', REPLACE_DEVICE, { request });
    return data.replaceDevice;
  } catch (err) {
    // A validation refusal runs nothing, so sending the older shape replaces the unit once.
    if (!refusedAsUnserved(err, REPLACE_DEVICE_REFUSALS)) throw err;
    const data = await gql('device-management', REPLACE_DEVICE_PREVIOUS, { request });
    return { ...data.replaceDevice, sessionsEnded: true };
  }
}

const DEVICE_REPLACEMENT_OPERATION = graphql(`
  query DeviceReplacementOperation($deviceToken: String!) {
    deviceReplacementOperation(deviceToken: $deviceToken) {
      operation
      actor
      committed
      reason
    }
  }
`);

const RESUME_DEVICE_REPLACEMENT = graphql(`
  mutation ResumeDeviceReplacement($operation: String!, $request: DeviceReplaceRequest!) {
    resumeDeviceReplacement(operation: $operation, request: $request) {
      replacement { id newCredentialToken retiredCredentialTokens }
      newCredential { id token credentialType credentialId }
    }
  }
`);

// An older pod does not serve the operation or the resume: the query reads as "nothing to
// resume" and the resume names why it cannot run, rather than failing as an unknown error.
const RESUME_REFUSALS = [unservedField('Query', 'deviceReplacementOperation'), unservedField('Mutation', 'resumeDeviceReplacement')];

export async function getDeviceReplacementOperation(deviceToken: string) {
  try {
    const data = await gql('device-management', DEVICE_REPLACEMENT_OPERATION, { deviceToken });
    return data.deviceReplacementOperation;
  } catch (err) {
    if (!refusedAsUnserved(err, RESUME_REFUSALS)) throw err;
    return null;
  }
}

export async function resumeDeviceReplacement(operation: string, request: ReplaceDeviceRequest) {
  try {
    const data = await gql('device-management', RESUME_DEVICE_REPLACEMENT, { operation, request });
    return data.resumeDeviceReplacement;
  } catch (err) {
    if (!refusedAsUnserved(err, RESUME_REFUSALS)) throw err;
    throw new Error('This service is still upgrading and cannot resume a replacement yet. Try again shortly.');
  }
}
