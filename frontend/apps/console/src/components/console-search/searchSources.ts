// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { listAreaGroups, listAreas, listAreaTypes } from '@/lib/api/areas';
import { listAssetGroups, listAssets, listAssetTypes } from '@/lib/api/assets';
import { listConnectors } from '@/lib/api/connectors';
import { listCustomerGroups, listCustomers, listCustomerTypes } from '@/lib/api/customers';
import { listDashboards } from '@/lib/api/dashboard-list';
import { listDeviceGroups, listDeviceProfiles, listDevices, listDeviceTypes } from '@/lib/api/device-management';
import { isForbiddenError } from '@/lib/api/errors';
import { listGeoFences } from '@/lib/api/geofences';
import { listIntegrations } from '@/lib/api/integrations';
import { listLocalFrames } from '@/lib/api/local-frames';
import { listMaintenanceWindows } from '@/lib/api/maintenance-windows';
import { listNotificationPolicyRecords } from '@/lib/api/notifications';
import { listProvisioningProfiles } from '@/lib/api/provisioning';
import { isAvailableAfterUpgrade } from '@/lib/api/rolling-upgrade';
import { listTrustAnchors } from '@/lib/api/trust-anchors';
import { listArtifacts, listRollouts } from '@/lib/api/update-management';

export type SearchRecord = { token: string; name?: string | null; publishedVersion?: number | null };
type Page = {
  results: SearchRecord[];
  pagination: { totalRecords?: number | null };
};
type PageRequest = { pageNumber: number; pageSize: number };
type Loader = (page: PageRequest, query: string) => Promise<Page>;

// Lists that have no name/token filter expose just one bounded page per open palette.
// Dashboards also use that page for token matches; their server filter only searches names.
const snapshotLists: Record<string, Loader> = {
  '/dashboards': (page) => listDashboards(page),
  '/device-profiles': listDeviceProfiles,
  '/device-groups': listDeviceGroups,
  '/assets': listAssets,
  '/asset-types': listAssetTypes,
  '/asset-groups': listAssetGroups,
  '/customers': listCustomers,
  '/customer-types': listCustomerTypes,
  '/customer-groups': listCustomerGroups,
  '/areas': listAreas,
  '/area-types': listAreaTypes,
  '/area-groups': listAreaGroups,
  '/geofences': listGeoFences,
  '/local-frames': listLocalFrames,
  '/maintenance-windows': listMaintenanceWindows,
  '/notification-policies': listNotificationPolicyRecords,
  '/provisioning-profiles': listProvisioningProfiles,
  '/trust-anchors': listTrustAnchors,
  '/integrations': listIntegrations,
  '/connectors': listConnectors,
  '/updates/artifacts': listArtifacts,
  '/updates/rollouts': listRollouts,
};

const filteredLists: Record<string, Loader> = {
  '/devices': (page, nameContains) => listDevices({ ...page, nameContains }),
  '/device-types': (page, nameContains) => listDeviceTypes({ ...page, nameContains }),
  '/dashboards': (page, name) => listDashboards({ ...page, name }),
};

export const RESULTS_PER_KIND = 4;
const SNAPSHOT_SIZE = 50;

export interface SearchBatch {
  rows: Record<string, SearchRecord[]>;
  refusedSearchPaths: Set<string>;
  limited: boolean;
  unavailable: boolean;
}

export async function readSearchLists(paths: readonly string[], query?: string): Promise<SearchBatch> {
  const lists = query === undefined ? snapshotLists : filteredLists;
  const pageSize = query === undefined ? SNAPSHOT_SIZE : RESULTS_PER_KIND;
  const batch: SearchBatch = { rows: {}, refusedSearchPaths: new Set(), limited: false, unavailable: false };
  await Promise.all(paths.map(async (path) => {
    const load = lists[path];
    if (!load) return;
    try {
      const { results, pagination } = await load({ pageNumber: 1, pageSize }, query ?? '');
      batch.rows[path] = results.slice(0, pageSize);
      if (pagination.totalRecords == null || pagination.totalRecords > batch.rows[path].length) {
        batch.limited = true;
      }
    } catch (error) {
      // An authority can change after the menu was rendered. A refused list contributes
      // neither results nor a visible error. Other failures leave coverage unknown.
      // Nor does one the server offers only after the upgrade.
      if (isAvailableAfterUpgrade(error)) return;
      if (isForbiddenError(error)) batch.refusedSearchPaths.add(path);
      else batch.unavailable = true;
    }
  }));
  return batch;
}
