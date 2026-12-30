// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { hasAuthority, type DecodedClaims } from '@devicechain/client';
import { packagesOffered } from '@/lib/api/automation-packages';
import { useQuery } from '@/lib/hooks/use-query';
import { mayWrite } from '@/lib/scope';
import { thisSession } from './work';

/** What adding a rule needs. The server checks it again; this only avoids offering a page that must refuse. */
export function mayImport(claims: DecodedClaims | null): boolean {
  return mayWrite(claims, 'device:write') && hasAuthority(claims, 'device:read') && hasAuthority(claims, 'event:read');
}

/** Whether the installation offers packages, asked once per session and only for a caller who may use them. */
export function usePackageOffer(allowed: boolean, session: number) {
  return useQuery(() => (allowed ? packagesOffered(thisSession()) : Promise.resolve('off' as const)), [allowed, session], [session]);
}
