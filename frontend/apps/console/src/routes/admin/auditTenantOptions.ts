// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ComboboxOption } from '@/components/ui/combobox';
import { tenantOption, type TenantLabel } from './tenants/TenantName';

/** The slice of a tenant deletion record the audit tenant filter needs. */
export interface RetainedJournal {
  token: string;
  epoch: string;
  retainedAuditTenant: string;
  completedAt?: string | null;
}

/**
 * Options for the audit page's tenant filter: every live tenant under its token, then every
 * COMPLETED tenant deletion under the key its retained journal entries are filed under.
 *
 * Only completed deletions have retained keys. The option includes the exact epoch
 * so historical deletions of the same ID are distinguishable.
 */
export function tenantFilterOptions(
  liveTenants: TenantLabel[],
  deletions: RetainedJournal[],
  deletedLabel: (token: string, completedAt: string) => string,
): ComboboxOption[] {
  const live = liveTenants.map(tenantOption);
  const deleted: ComboboxOption[] = deletions
    .filter((d) => d.completedAt && d.retainedAuditTenant)
    .map((d) => ({
      value: d.retainedAuditTenant,
      label: deletedLabel(d.token, d.completedAt as string),
      description: d.epoch,
    }));
  return [...live, ...deleted];
}
