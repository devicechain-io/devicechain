// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql, type TypedDocument } from '@devicechain/client';

import { DEVICE_NAMES } from './queries';

export interface InventoryRow {
  token: string;
  name: string | null;
}

export interface InventoryGroup extends InventoryRow {
  /** The published version listed when the group was picked, or null for a static group. */
  version: number | null;
}

export interface InventoryPage<Row, Cursor = number> {
  rows: Row[];
  next: Cursor | null;
}

/** Optional read capability for a live dashboard host. Every page uses the viewer's session. */
export interface DashboardInventory {
  devices(page: number, deviceType: string | undefined, signal: AbortSignal): Promise<InventoryPage<InventoryRow>>;
  assets(parent: string | null, page: number, signal: AbortSignal): Promise<InventoryPage<InventoryRow>>;
  assetDevices(asset: string, page: number, deviceType: string | undefined, signal: AbortSignal): Promise<InventoryPage<InventoryRow>>;
  groups(page: number, signal: AbortSignal): Promise<InventoryPage<InventoryGroup>>;
  groupDevices(group: InventoryGroup, after: string | null, deviceType: string | undefined, signal: AbortSignal): Promise<InventoryPage<InventoryRow, string>>;
}

const PAGE_SIZE = 25;
type Pagination = { pageNumber: number; pageSize: number };
interface SearchPage<Row> {
  results: Row[];
  pagination: { pageEnd: number | null; totalRecords: number | null };
}
type DeviceRow = InventoryRow & { deviceType?: { token: string } | null };
type GroupRow = InventoryRow & { membershipMode: string; activeVersion: number | null };

export const INVENTORY_DEVICES = `query DashboardInventoryDevices($criteria: DeviceSearchCriteria!) {
  devices(criteria: $criteria) { results { token name } pagination { pageEnd totalRecords } }
}` as unknown as TypedDocument<{ devices: SearchPage<InventoryRow> }, { criteria: Pagination & { deviceType?: string } }>;

export const INVENTORY_ASSETS = `query DashboardInventoryAssets($parent: String, $pagination: PaginationInput!) {
  assetChildren(parentToken: $parent, pagination: $pagination) { results { token name } pagination { pageEnd totalRecords } }
}` as unknown as TypedDocument<{ assetChildren: SearchPage<InventoryRow> }, { parent: string | null; pagination: Pagination }>;

export const INVENTORY_ASSET_DEVICES = `query DashboardInventoryAssetDevices($criteria: AnchorDeviceSearchCriteria!) {
  anchorDevices(criteria: $criteria) { results { token name deviceType { token } } pagination { pageEnd totalRecords } }
}` as unknown as TypedDocument<{ anchorDevices: SearchPage<DeviceRow> }, { criteria: Pagination & { targetType: 'asset'; target: string } }>;

export const INVENTORY_GROUPS = `query DashboardInventoryGroups($criteria: EntityGroupSearchCriteria!) {
  entityGroups(criteria: $criteria) { results { token name membershipMode activeVersion } pagination { pageEnd totalRecords } }
}` as unknown as TypedDocument<{ entityGroups: SearchPage<GroupRow> }, { criteria: Pagination & { memberType: 'device' } }>;

export const INVENTORY_GROUP_DEVICES = `query DashboardInventoryGroupDevices($group: String!, $version: Int, $after: String, $limit: Int!) {
  resolveDeviceGroupTargets(groupToken: $group, version: $version, afterId: $after, limit: $limit) {
    rejected deviceTokens nextCursor
  }
}` as unknown as TypedDocument<{
  resolveDeviceGroupTargets: { rejected: boolean; deviceTokens: string[]; nextCursor: string | null };
}, { group: string; version?: number; after: string | null; limit: number }>;

function numberedPage<Row>({ results, pagination }: SearchPage<Row>, page: number): InventoryPage<Row> {
  const { pageEnd, totalRecords } = pagination;
  return { rows: results, next: pageEnd != null && totalRecords != null && pageEnd < totalRecords ? page + 1 : null };
}

const pageOf = (pageNumber: number): Pagination => ({ pageNumber, pageSize: PAGE_SIZE });
const filterDevices = (rows: DeviceRow[], type: string | undefined) =>
  type ? rows.filter((row) => row.deviceType?.token === type) : rows;

export const liveDashboardInventory: DashboardInventory = {
  async devices(page, deviceType, signal) {
    const { devices } = await gql('device-management', INVENTORY_DEVICES, { criteria: { ...pageOf(page), deviceType } }, { signal });
    return numberedPage(devices, page);
  },
  async assets(parent, page, signal) {
    const { assetChildren } = await gql('device-management', INVENTORY_ASSETS, { parent, pagination: pageOf(page) }, { signal });
    return numberedPage(assetChildren, page);
  },
  async assetDevices(asset, page, type, signal) {
    const { anchorDevices } = await gql('device-management', INVENTORY_ASSET_DEVICES, {
      criteria: { ...pageOf(page), targetType: 'asset', target: asset },
    }, { signal });
    const result = numberedPage(anchorDevices, page);
    return { ...result, rows: filterDevices(result.rows, type) };
  },
  async groups(page, signal) {
    const { entityGroups } = await gql('device-management', INVENTORY_GROUPS, {
      criteria: { ...pageOf(page), memberType: 'device' },
    }, { signal });
    const result = numberedPage(entityGroups, page);
    const rows = result.rows.flatMap<InventoryGroup>(({ token, name, activeVersion, membershipMode }) => {
      if (membershipMode === 'static') return [{ token, name, version: null }];
      if (membershipMode === 'dynamic' && activeVersion != null) return [{ token, name, version: activeVersion }];
      return [];
    });
    return { rows, next: result.next };
  },
  async groupDevices(group, after, type, signal) {
    const { resolveDeviceGroupTargets: page } = await gql('device-management', INVENTORY_GROUP_DEVICES, {
      group: group.token, version: group.version ?? undefined, after, limit: PAGE_SIZE,
    }, { signal });
    if (page.rejected) throw new Error('Group membership unavailable');
    if (page.deviceTokens.length === 0) return { rows: [], next: page.nextCursor };
    // A separate, scoped device read supplies the names. Only devices returned by both
    // operations may appear, including when a device disappears between the two reads.
    const { devicesByToken } = await gql('device-management', DEVICE_NAMES, { tokens: page.deviceTokens }, { signal });
    const byToken = new Map(filterDevices(devicesByToken, type).map((row) => [row.token, row]));
    const rows = page.deviceTokens.flatMap((token) => {
      const row = byToken.get(token);
      return row ? [row] : [];
    });
    return { rows, next: page.nextCursor };
  },
};
