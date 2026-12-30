// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The time devices spent in each square of a local frame, served by event-management.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/event-management';
import type { LocalDwellGridQuery, LocalDwellGridQueryVariables } from '@/gql/event-management/graphql';
import { servedAfterUpgrade, unservedField } from '@/lib/api/rolling-upgrade';

export type LocalDwellGrid = LocalDwellGridQuery['localDwellGrid'];
export type DwellGridInput = LocalDwellGridQueryVariables;

const LOCAL_DWELL_GRID = graphql(`
  query LocalDwellGrid(
    $deviceTokens: [String!]!
    $startTime: String!
    $endTime: String!
    $frame: PathFrameInput!
    $minX: Float!
    $maxX: Float!
    $minY: Float!
    $maxY: Float!
    $cellSize: Float!
    $band: DwellBandInput!
  ) {
    localDwellGrid(
      deviceTokens: $deviceTokens
      startTime: $startTime
      endTime: $endTime
      frame: $frame
      minX: $minX
      maxX: $maxX
      minY: $minY
      maxY: $maxY
      cellSize: $cellSize
      band: $band
    ) {
      cells {
        x
        y
        deviceSeconds
      }
      creditedSeconds
      coverage
      excluded {
        unsupported
        longGap
        invalidFix
        outsideXY
        outsideZ
      }
    }
  }
`);

/** The whole answer or an error: the server gives no total it could not finish. */
export async function getLocalDwellGrid(input: DwellGridInput): Promise<LocalDwellGrid> {
  return (await servedAfterUpgrade(unservedField('Query', 'localDwellGrid'), () =>
    gql('event-management', LOCAL_DWELL_GRID, input))).localDwellGrid;
}
