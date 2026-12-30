// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { hasAuthority, isScoped, type DecodedClaims } from '@devicechain/client';

/**
 * What a person may do with outcome intents. The services check every call again; this decides what to ask
 * and what to offer. Agents and members limited to a customer are refused all of it. Stop needs device:write
 * alone, so that whoever may change a device can also end what changes it.
 */
export function outcomeAccess(claims: DecodedClaims | null) {
  const human = claims?.typ === 'access' && !claims.agentOrigin && !isScoped(claims);
  const can = (...authorities: string[]) => human && authorities.every(authority => hasAuthority(claims, authority));
  const access = {
    read: can('intent:read', 'device:read'),
    runs: can('device:read'),
    stop: can('device:write'),
    // A superuser acting in the tenant may read, retire and stop, but publishing takes a member's own session.
    create: can('intent:write', 'device:read') && !claims?.actingAsSuperuser,
    superuser: human && !!claims?.actingAsSuperuser,
    write: can('intent:write', 'device:read'),
    retire: can('intent:write'),
    prepare: can('intent:actuation-policy'),
    start: can('intent:actuation-policy', 'device:write', 'fleet:operate'),
  };
  return { ...access, page: access.read || access.stop };
}
