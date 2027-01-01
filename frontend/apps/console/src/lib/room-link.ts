// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { RoomOwner } from '@/lib/api/room-fences';

/** What the server names the geofence of a room. A person can give one such an ID too, so the owner is always looked up. */
export const ROOM_TOKEN = /^room-[0-9a-f]{16}$/;

export const roomPath = ({ buildingToken, roomKey }: RoomOwner) =>
  '/buildings/' + encodeURIComponent(buildingToken) + '?room=' + encodeURIComponent(roomKey);
