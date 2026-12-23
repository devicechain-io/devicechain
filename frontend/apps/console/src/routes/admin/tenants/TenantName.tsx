// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { CopyToken } from '@/components/ui/copy-token';
import type { ComboboxOption } from '@/components/ui/combobox';

export type TenantLabel = { token: string; name?: string | null };

export function tenantName({ token, name }: TenantLabel): string {
  return name?.trim() || token;
}

export function tenantOption(tenant: TenantLabel): ComboboxOption {
  const name = tenantName(tenant);
  return {
    value: tenant.token,
    label: name === tenant.token ? name : `${name} (${tenant.token})`,
  };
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
