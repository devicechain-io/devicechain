// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The device-management side of "Set up a solution". Its own module and generated documents, so the
// first download does not carry them.
import { gql, type RequestOptions } from '@devicechain/client';
import { graphql } from '@/gql/solution-devices';

const STAGE_SOLUTION_DEVICES = graphql(`
  mutation StageSolutionDevices($requestId: ID!, $deviceBundleJson: String!) {
    stageSolutionDevices(requestId: $requestId, deviceBundleJson: $deviceBundleJson) {
      profileToken
      deviceTypeToken
      replayed
    }
  }
`);

/** Safe to repeat with the same arguments: a repeat answers with what the first call created. */
export async function stageSolutionDevices(requestId: string, deviceBundleJson: string, options?: RequestOptions): Promise<void> {
  await gql('device-management', STAGE_SOLUTION_DEVICES, { requestId, deviceBundleJson }, options);
}
