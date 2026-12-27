// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { hasAuthority, type DecodedClaims } from '@devicechain/client';

/** The areas that own agent proposals. Kept light so routes can import it. */
export type ProposalArea = 'device-management' | 'command-delivery' | 'automation';
/** The area that owns agent command proposals. */
export const COMMAND_PROPOSAL_AREA: ProposalArea = 'command-delivery';
/** The area that owns the intents agents propose; only some instances run it. */
export const INTENT_PROPOSAL_AREA: ProposalArea = 'automation';
/** Every area the Approvals inbox lists, in tab order; omission elsewhere means device-management. */
export const PROPOSAL_AREAS: readonly ProposalArea[] = ['device-management', 'command-delivery', 'automation'];

/** Whether this person may open the inbox without being an alarm approver: they read commands, or hold what a bulk change or an intent needs. */
export const readsWithoutStanding = (claims: DecodedClaims | null) => hasAuthority(claims, 'command:read') ||
  (hasAuthority(claims, 'device:write') && hasAuthority(claims, 'fleet:operate')) ||
  (hasAuthority(claims, 'intent:write') && hasAuthority(claims, 'device:read'));
