// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { hasAuthority, isScoped, type DecodedClaims } from '@devicechain/client';

export function canExportEvents(claims: DecodedClaims | null) {
  return claims?.typ === 'access' && !claims.agentOrigin && !isScoped(claims) && hasAuthority(claims, 'event:export');
}
