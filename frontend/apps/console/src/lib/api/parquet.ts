// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { tenantSessionSignal } from '@/auth/tenantSession';
import { graphql } from '@/gql/event-management';
import type { ParquetExportQuery, SaveParquetDestinationMutationVariables, SetParquetExportMutationVariables } from '@/gql/event-management/graphql';
import { servedAfterUpgrade, unservedField } from './rolling-upgrade';

export type ExportStatus = ParquetExportQuery['parquetExport'];

const AVAILABLE = graphql(`
  query ParquetAvailable { parquetExport { available } }
`);
export async function parquetAvailable() {
  return (await servedAfterUpgrade(unservedField('Query', 'parquetExport'),
    () => gql('event-management', AVAILABLE))).parquetExport.available;
}

// A gap cursor belongs to one run. Keep that run alone under the cursor.
const STATUS = graphql(`
  query ParquetExport($after: String, $withGaps: Boolean!, $gapAfter: String) {
    parquetExport {
      available expected state schedule holdReason
      target { endpoint region bucket credentialConfigured tested }
      runs(first: 1, after: $after) {
        nodes {
          cycle state finishedAt readings published missing rootKey
          gaps(after: $gapAfter) @include(if: $withGaps) {
            nodes { earliest latest expected missing }
            nextCursor
          }
        }
        nextCursor
      }
    }
  }
`);
export async function getParquetExport(after?: string, withGaps = false, gapAfter?: string) {
  return (await servedAfterUpgrade(unservedField('Query', 'parquetExport'),
    () => gql('event-management', STATUS, { after, withGaps, gapAfter }))).parquetExport;
}

const SAVE = graphql(`
  mutation SaveParquetDestination($expected: String!, $target: ParquetTargetInput!, $credential: ParquetCredentialInput!) {
    saveParquetDestination(expected: $expected, target: $target, credential: $credential) { expected }
  }
`);
export async function saveDestination(input: SaveParquetDestinationMutationVariables) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'saveParquetDestination'),
    () => gql('event-management', SAVE, input, { signal: tenantSessionSignal() }))).saveParquetDestination.expected;
}

const PROBE = graphql(`
  mutation TestParquetDestination($expected: String!) {
    testParquetDestination(expected: $expected) { result }
  }
`);
export async function testDestination(expected: string) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'testParquetDestination'),
    () => gql('event-management', PROBE, { expected }, { signal: tenantSessionSignal() }))).testParquetDestination.result;
}

const SET = graphql(`
  mutation SetParquetExport($expected: String!, $action: ParquetAction!, $schedule: ParquetSchedule) {
    setParquetExport(expected: $expected, action: $action, schedule: $schedule) { expected }
  }
`);
export async function setExport(input: SetParquetExportMutationVariables) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'setParquetExport'),
    () => gql('event-management', SET, input, { signal: tenantSessionSignal() }))).setParquetExport.expected;
}
