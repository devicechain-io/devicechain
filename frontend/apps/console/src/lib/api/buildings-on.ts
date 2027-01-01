// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Asks whether buildings are switched on. Apart from the building API, so asking does not load that.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';

const BUILDINGS_ON = graphql(`
  query BuildingsOn {
    buildingsByToken(tokens: []) {
      token
    }
  }
`);

/** Resolves where buildings are on. Otherwise it rejects with the server's reason. */
export const readBuildingsOn = (session: AbortSignal) =>
  gql('device-management', BUILDINGS_ON, undefined, { signal: session, ownsSession: () => !session.aborted });
