// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId } from 'react';
import { Button } from '@/components/ui/button';
import { CopyToken } from '@/components/ui/copy-token';
import { tenantName } from '@/routes/admin/tenants/TenantName';
import type { Membership } from '@/lib/api/user-management';

export function TenantChoice({
  membership,
  disabled,
  onSelect,
  status,
}: {
  membership: Membership;
  disabled?: boolean;
  onSelect: (tenant: string) => void;
  status?: string;
}) {
  const { tenant, tenantName: name } = membership;
  const label = tenantName({ token: tenant, name });
  const copyId = useId();

  return (
    <div className="min-w-0 rounded-md border border-border p-1">
      <Button
        type="button"
        variant="ghost"
        className="h-auto min-h-9 w-full justify-between whitespace-normal text-left"
        aria-describedby={label !== tenant ? copyId : undefined}
        disabled={disabled}
        onClick={() => onSelect(tenant)}
      >
        <span className="min-w-0 wrap-anywhere">{label}</span>
        {status && <span className="text-xs text-muted-foreground">{status}</span>}
      </Button>
      <span id={copyId} hidden>{tenant}</span>
      <div className="px-3 pb-1">
        <CopyToken value={tenant} display={label === tenant ? '' : undefined} className="max-w-full [&>span]:whitespace-normal [&>span]:wrap-anywhere" />
      </div>
    </div>
  );
}
