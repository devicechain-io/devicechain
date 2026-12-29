// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  recordColumn,
  createdColumn,
  type RegistryResource,
} from '@/components/registry';
import { listGeoFences, getGeoFence, getGeoFenceKinds, deleteGeoFence, type GeoFence } from '@/lib/api/geofences';
import { isScoped } from '@devicechain/client';
import { RouteSuspense } from '@/components/RouteSuspense';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { PRISM_3D } from './zones/zone';
import { GeoFenceForm } from './GeoFenceForm';
import { CrossingsPanel } from './CrossingsPanel';
import { FenceHistoryPanel } from './FenceHistoryPanel';
import { fromGeometryDocument, heightRangeOf } from './geometry';
import { HeightRangeText } from './HeightRangeField';

const HeatPanel = lazy(() => import('./zones/HeatPanel'));

/** The vertex count an operator drew — the closing position is not one of them. */
function vertexCount(fence: GeoFence): number | null {
  const vertices = fromGeometryDocument(fence.geometry);
  return vertices ? vertices.length : null;
}

export const geofenceResource: RegistryResource<GeoFence> = {
  basePath: '/geofences',
  i18nKey: 'geofence',
  banner: 'areas',
  // eslint-disable-next-line i18next/no-literal-string -- authorities, not text.
  createRequires: ['device:write', 'location:read'],
  list: listGeoFences,
  load: getGeoFence,
  remove: deleteGeoFence,
  idOf: (f) => f.id,
  tokenOf: (f) => f.token,
  nameOf: (f) => f.name,
  columns: [
    recordColumn<GeoFence>(),
    {
      header: 'entities:geofenceColVertices',
      cell: (f) => {
        const count = vertexCount(f);
        // An em dash rather than 0: a geometry this console cannot read is not a
        // fence with no corners, and showing 0 would invite someone to "fix" it
        // by redrawing over a shape that is perfectly valid to the engine.
        return count === null ? (
          <span className="text-muted-foreground">—</span>
        ) : (
          <span className="tabular-nums">{count}</span>
        );
      },
    },
    {
      header: 'entities:geofenceColHeight',
      cell: (f) => <HeightRangeText range={heightRangeOf(f.geometry)} />,
    },
    createdColumn<GeoFence>(),
  ],
  // 🔴 Keyed on the entity. The form seeds its ring and closed-state from the
  // entity ONCE, so a page that swapped in a different fence under a mounted form
  // would leave the previous fence's geometry in state — and updateGeoFence is a
  // full replace, so the next save would write it onto the new token. No route in
  // the console does that today; the key means none can start to.
  renderForm: (fence, onDone) => (
    <GeoFenceForm key={fence?.id ?? 'new'} entity={fence} onDone={onDone} />
  ),
  detailTabs: [
    {
      value: 'crossings',
      label: 'entities:geofenceCrossingsTab',
      // eslint-disable-next-line i18next/no-literal-string -- an authority, not text.
      requires: 'location:read',
      render: (fence) => <CrossingsPanel key={fence.id} entity={fence} />,
    },
    {
      value: 'heat',
      label: 'entities:geofenceHeatTab',
      // eslint-disable-next-line i18next/no-literal-string -- an authority, not text.
      requires: 'location:read',
      // Part of the 3D zones Preview, and only for a member who may see the whole tenant.
      offered: async (claims) => !isScoped(claims) && (await getGeoFenceKinds()).includes(PRISM_3D),
      render: (fence) => <RouteSuspense><HeatPanel key={fence.id} entity={fence} /></RouteSuspense>,
    },
    {
      value: 'history',
      label: 'entities:geofenceHistoryTab',
      // Keyed like the form: the panel holds a chosen version in state, and a
      // different fence must not inherit it.
      render: (fence) => <FenceHistoryPanel key={fence.id} entity={fence} />,
    },
  ],
};
