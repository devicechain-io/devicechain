// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { hasAuthority, isScoped, type DecodedClaims } from '@devicechain/client';

export function bulkAccess(claims: DecodedClaims | null) {
  const human = claims?.typ === 'access' && !claims.agentOrigin && !isScoped(claims);
  const read = human && hasAuthority(claims, 'device:read');
  const stop = human && hasAuthority(claims, 'device:write');
  const operate = stop && hasAuthority(claims, 'fleet:operate');
  const otaRead = read && hasAuthority(claims, 'artifact:read');
  const otaOperate = otaRead && operate && hasAuthority(claims, 'artifact:write');
  const commandRead = read && hasAuthority(claims, 'command:read');
  const commandOperate = commandRead && operate && hasAuthority(claims, 'command:write');
  return { read, stop, operate, otaRead, otaOperate, commandRead, commandOperate };
}
