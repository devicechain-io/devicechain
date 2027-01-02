// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  recordColumn,
  createdColumn,
  type RegistryResource,
} from '@/components/registry';
import { listGeoFences, getGeoFence, getGeoFenceKinds, deleteGeoFence, type GeoFence } from '@/lib/api/geofences';
import { ROOM_TOKEN } from '@/lib/room-link';
import type { RoomOwner } from '@/lib/api/room-fences';
import { buildingsHere } from '@/lib/buildings-here';
import { tenantSessionSignal } from '@/auth/tenantSession';
import { isScoped } from '@devicechain/client';
import { RouteSuspense } from '@/components/RouteSuspense';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { useTranslation } from 'react-i18next';
import { withTexts } from '@/i18n/lazyEnglish';
import { PRISM_3D, localShapeOf, zoneOf, type SavedZone } from './zones/zone';
import { GeoFenceForm } from './GeoFenceForm';
import { CrossingsPanel } from './CrossingsPanel';
import { FenceHistoryPanel } from './FenceHistoryPanel';
import { fromGeometryDocument, heightRangeOf } from './geometry';
import { HeightRangeText } from './HeightRangeField';
import '@/i18n/lazy/entities';

const RoomFenceView = lazy(() => withTexts('buildings', () => import('./zones/RoomFenceView')));
const HeatPanel = lazy(() => import('./zones/HeatPanel'));

/** The vertex count an operator drew — the closing position is not one of them. */
function vertexCount(fence: GeoFence): number | null {
  const vertices = fromGeometryDocument(fence.geometry);
  return vertices ? vertices.length : null;
}

/** A prism's or corridor's points are corners or waypoints of its own, not those of a ring on the map. */
function ZonePoints({ zone: { draft } }: { zone: SavedZone }) {
  const { t } = useTranslation('entities');
  return t(draft.kind === PRISM_3D ? 'geofenceListPrism' : 'geofenceListCorridor', { count: draft.points.length });
}

/** How low and high a zone reaches. These are metres of its frame, not of the ellipsoid. */
function ZoneHeights({ minZ, maxZ }: { minZ: number; maxZ: number }) {
  const { t, i18n } = useTranslation('entities');
  const format = new Intl.NumberFormat(i18n.language, { maximumFractionDigits: 2 });
  return <span className="tabular-nums">{t('geofenceHeightInFrame', { min: format.format(minZ), max: format.format(maxZ) })}</span>;
}

/** A geofence, and the building room that owns it when one does. The list does not ask for owners. */
export type OwnedFence = GeoFence & { owner?: RoomOwner | null };

/** The room that owns a geofence. One that cannot be read is left out: the server still refuses a change of it. */
async function ownerOf(token: string): Promise<RoomOwner | null> {
  // Whose page this is. A switch of tenant during the waits below must not send the token for the next one.
  const signal = tenantSessionSignal();
  if (!ROOM_TOKEN.test(token) || await buildingsHere() !== 'on') return null;
  return import('@/lib/api/room-fences').then((m) => m.roomOwnerOf(token, signal)).catch(() => null);
}

async function loadFence(token: string): Promise<OwnedFence | null> {
  const [fence, owner] = await Promise.all([getGeoFence(token), ownerOf(token)]);
  return fence && { ...fence, owner };
}

export const geofenceResource: RegistryResource<OwnedFence> = {
  basePath: '/geofences',
  i18nKey: 'geofence',
  banner: 'areas',
  // eslint-disable-next-line i18next/no-literal-string -- authorities, not text.
  createRequires: ['device:write', 'location:read'],
  list: listGeoFences,
  load: loadFence,
  removable: (f) => !f.owner,
  remove: deleteGeoFence,
  idOf: (f) => f.id,
  tokenOf: (f) => f.token,
  nameOf: (f) => f.name,
  columns: [
    recordColumn<GeoFence>(),
    {
      header: 'entities:geofenceColVertices',
      cell: (f) => {
        const zone = zoneOf(f.geometry);
        if (zone) return <ZonePoints zone={zone} />;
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
      cell: (f) => {
        const zone = zoneOf(f.geometry) && localShapeOf(f.kind, f.geometry);
        return zone ? <ZoneHeights minZ={zone.extent.minZ} maxZ={zone.extent.maxZ} /> : <HeightRangeText range={heightRangeOf(f.geometry)} />;
      },
    },
    createdColumn<GeoFence>(),
  ],
  // 🔴 Keyed on the entity. The form seeds its ring and closed-state from the
  // entity ONCE, so a page that swapped in a different fence under a mounted form
  // would leave the previous fence's geometry in state — and updateGeoFence is a
  // full replace, so the next save would write it onto the new token. No route in
  // the console does that today; the key means none can start to.
  // The server refuses every change of a fence that a building room owns.
  renderForm: (fence, onDone) => fence?.owner ? <RouteSuspense><RoomFenceView fence={fence} owner={fence.owner} /></RouteSuspense> : (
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
