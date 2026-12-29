// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/favourite-devices';

const DEVICES_BY_ID = graphql(`
  query FavouriteDevices($ids: [ID!]!) {
    devicesById(ids: $ids) { id token name }
  }
`);

/** The devices with these record IDs that the caller may read; the others are left out. */
export async function getDevicesById(ids: string[]) {
  return (await gql('device-management', DEVICES_BY_ID, { ids })).devicesById;
}
