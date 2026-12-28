// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { CopyToken } from '@/components/ui/copy-token';
import type { ComboboxOption } from '@/components/ui/combobox';
import { recordLabel, recordName, type NamedRecord } from '@/lib/record-name';

export type TenantLabel = NamedRecord;
export const tenantName = recordName;

export function tenantOption(tenant: TenantLabel): ComboboxOption {
  return { value: tenant.token, label: recordLabel(tenant) };
}

export function TenantName(tenant: TenantLabel) {
  const name = tenantName(tenant);
  return (
    <span className="inline-flex min-w-0 flex-wrap items-center gap-2">
      {name !== tenant.token && <span className="wrap-anywhere font-medium">{name}</span>}
      <CopyToken value={tenant.token} />
    </span>
  );
}
