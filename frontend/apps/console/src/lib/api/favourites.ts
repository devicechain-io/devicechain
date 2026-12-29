// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A person's pins in this tenant, in their own generated module so nothing here is in the first download.

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/favourites';
import type { FavouriteTarget, MyFavouritesQuery } from '@/gql/favourites/graphql';
import type { NamedRecord } from '@/lib/record-name';
import { listDashboards } from './dashboard-list';
import { isForbiddenError } from './errors';
import { getDevicesById } from './favourite-devices';
import { servedAfterUpgrade, unservedField, unservedInputField } from './rolling-upgrade';

export type Favourite = MyFavouritesQuery['myFavourites'][number];

const MY_FAVOURITES = graphql(`
  query MyFavourites {
    myFavourites { kind key }
  }
`);
/** Newest first. */
export async function getMyFavourites(): Promise<Favourite[]> {
  return (await servedAfterUpgrade(unservedField('Query', 'myFavourites'), () => gql('user-management', MY_FAVOURITES))).myFavourites;
}

const SET_FAVOURITE = graphql(`
  mutation SetFavourite($target: FavouriteTarget!, $pinned: Boolean!) {
    setFavourite(target: $target, pinned: $pinned) { kind key }
  }
`);
/** Answers the whole list as it now is. */
export async function setFavourite({ kind, key }: FavouriteTarget, pinned: boolean): Promise<Favourite[]> {
  return (await servedAfterUpgrade(unservedField('Mutation', 'setFavourite'),
    () => gql('user-management', SET_FAVOURITE, { target: { kind, key }, pinned }))).setFavourite;
}

const LOOKUPS = {
  DEVICE: getDevicesById,
  DASHBOARD: async (ids: string[]) => (await servedAfterUpgrade(unservedInputField('DashboardSearchCriteria', 'ids'),
    () => listDashboards({ pageNumber: 1, pageSize: ids.length, ids }))).results,
};
export type RecordKind = keyof typeof LOOKUPS;
/** The records of one kind by record ID, or why they could not be read. */
export type FavouriteRecords = Record<RecordKind, { records: Map<string, NamedRecord>; error?: unknown }>;

/**
 * What the pinned devices and dashboards are called now, with one request for each kind that has a pin.
 * A record missing from the answer is gone or no longer readable by this person; the two look the same.
 */
export async function getFavouriteRecords(pins: Favourite[]): Promise<FavouriteRecords> {
  const read = async (kind: RecordKind) => {
    const ids = pins.filter((pin) => pin.kind === kind).map(({ key }) => key);
    const records = new Map<string, NamedRecord>();
    if (ids.length === 0) return { records };
    try {
      // By record ID alone: another record that took over the old token is not the one pinned.
      for (const { id, token, name } of await LOOKUPS[kind](ids)) if (ids.includes(id)) records.set(id, { token, name });
      return { records };
    } catch (error) {
      return isForbiddenError(error) ? { records } : { records, error };
    }
  };
  const [DEVICE, DASHBOARD] = await Promise.all([read('DEVICE'), read('DASHBOARD')]);
  return { DEVICE, DASHBOARD };
}
