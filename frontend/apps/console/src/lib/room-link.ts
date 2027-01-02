// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/** What the server names the geofence of a room. A person can give one such an ID too, so the owner is always looked up. */
export const ROOM_TOKEN = /^room-[0-9a-f]{16}$/;

/** Names the geofence, not the room: a later room can have the same key, and never the same geofence. */
export const roomPath = (building: string, fence: string) =>
  '/buildings/' + encodeURIComponent(building) + '?fence=' + encodeURIComponent(fence);
