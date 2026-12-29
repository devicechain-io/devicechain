// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { hasAuthority, isScoped, type DecodedClaims } from '@devicechain/client';
import { bulkAccess } from '@/routes/bulk-changes/access';
import type { WaitingSource } from './model';

/** Whether an area runs here, from capability discovery. */
export type AreaAbsent = (area: 'command-delivery' | 'update-management' | 'automation') => boolean;

/** Whether this person may vote in reviews of intents and of outcome intents: their list and its buttons ask the same. */
export const mayVoteOnIntents = (claims: DecodedClaims | null) => !!claims && !claims.agentOrigin && !isScoped(claims) &&
  ['intent:read', 'device:read', 'device:write', 'fleet:operate'].every(authority => hasAuthority(claims, authority));

/**
 * The sources worth asking for this person: those whose approve operation their authorities admit, in areas
 * that are installed. It only decides what to ask. Each area still answers for itself and still checks every
 * decision. An area whose presence is unknown is asked, so an outage shows as one rather than as nothing waiting.
 * Kept free of imports the navigation would not otherwise load.
 */
export function eligibleSources(claims: DecodedClaims | null, absent: AreaAbsent): WaitingSource['id'][] {
  if (!claims || claims.agentOrigin || isScoped(claims)) return [];
  const can = (...authorities: string[]) => authorities.every(authority => hasAuthority(claims, authority));
  const out: WaitingSource['id'][] = [];
  // Agent proposals about alarms and about bulk changes share one list.
  if (can('alarm:read', 'alarm:write') || can('device:read', 'device:write', 'fleet:operate')) out.push('alarms');
  if (can('command:read', 'command:write') && !absent('command-delivery')) out.push('commands');
  if (can('intent:read', 'intent:write', 'device:read') && !absent('automation')) out.push('intentProposals');
  if (can('device:read', 'device:write')) out.push('changeReviews');
  if (bulkAccess(claims).operate) out.push('bulkChanges');
  if (can('artifact:read', 'artifact:write') && !absent('update-management')) out.push('rollouts');
  if (mayVoteOnIntents(claims) && !absent('automation')) out.push('intents', 'outcomes');
  return out;
}
