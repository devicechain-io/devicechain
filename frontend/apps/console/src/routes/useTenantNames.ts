// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react';
import { getIdentityMembershipNames } from '@/lib/api/user-management';

/**
 * Tenant display names for a list about to be shown, keyed by tenant ID. The list renders
 * at once with IDs and the names fill in when the one read answers; a refused or failed
 * read leaves IDs. It only overlays labels: it never replaces the membership list and never
 * touches a choice in progress. A sole membership is entered without a list, so it asks for
 * nothing.
 */
export function useTenantNames(identityToken: string | null | undefined, tenantCount: number, enabled = true): Record<string, string> {
  const [names, setNames] = useState<Record<string, string>>({});
  const wanted = enabled && !!identityToken && tenantCount > 1;
  useEffect(() => {
    if (!wanted || !identityToken) return;
    let current = true;
    void getIdentityMembershipNames(identityToken).then((found) => {
      if (current) setNames(found);
    });
    return () => {
      current = false;
    };
  }, [wanted, identityToken]);
  return names;
}
