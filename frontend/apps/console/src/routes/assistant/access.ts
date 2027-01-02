// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { hasAuthority, isScoped, type DecodedClaims } from '@devicechain/client';

export const ASSISTANT_POLICY = 'ai:assistant-policy';

// The server answers only a member's own sign-in, for the whole tenant. The rest is not offered it.
const member = (claims: DecodedClaims | null) =>
  claims?.typ === 'access' && !claims.agentOrigin && !claims.actingAsSuperuser && !isScoped(claims);

export const mayAsk = (claims: DecodedClaims | null) => member(claims) && hasAuthority(claims, 'ai:assistant');
export const mayManage = (claims: DecodedClaims | null) => member(claims) && hasAuthority(claims, ASSISTANT_POLICY);
