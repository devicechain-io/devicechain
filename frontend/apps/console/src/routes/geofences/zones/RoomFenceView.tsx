// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The geofence of a building room: to look at, and the way to the building, where it is changed.
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { Button } from '@/components/ui/button';
import { Notice } from '@/components/ui/notice';
import type { GeoFence } from '@/lib/api/geofences';
import type { RoomOwner } from '@/lib/api/room-fences';
import { roomPath } from '@/lib/room-link';
import { recordName } from '@/lib/record-name';
import '@/i18n/lazy/buildings';
import ZoneView from './ZoneView';
import { zoneOf } from './zone';

export default function RoomFenceView({ fence, owner }: { fence: GeoFence; owner: RoomOwner }) {
  const { t } = useTranslation('buildings');
  const zone = zoneOf(fence.geometry);
  return (
    <div className="space-y-4">
      <Notice title={t('fenceOwned', { room: owner.roomName, floor: owner.floorName, building: recordName({ token: owner.buildingToken, name: owner.buildingName }) })} action={<Button size="sm" variant="outline" asChild><Link to={roomPath(owner.buildingToken, fence.token)}>{t('fenceToBuilding')}</Link></Button>}>{t('fenceOwnedText')}</Notice>
      {zone && <ZoneView zone={zone} />}
    </div>
  );
}
