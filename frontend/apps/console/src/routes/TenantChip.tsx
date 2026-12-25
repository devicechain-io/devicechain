// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Building2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { scopeAnchorRefs } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useCurrentTenant } from '@/auth/TenantProvider';
import { TenantName, tenantName } from '@/routes/admin/tenants/TenantName';
import { useBrandingLogoSrc } from '@/lib/useBrandingLogo';
import { scopeName, scopeRefs, useScopeNames } from '@/routes/members/ScopeBadges';

// The tenant-context chip shown top-right in every tenant-app page header. Shows
// the tenant name + token, and the tenant's branding logo in place of the generic
// icon when set (ADR-038). The logo is rendered only in an <img> (never inlined),
// so an SVG-via-https logo cannot execute script; an object-store logo (ADR-058)
// is fetched with the caller's token by useBrandingLogoSrc.
//
// For a member limited to part of the tenant (a customer user) the chip also names what
// they are limited to — customers and groups of devices, by name — and the role they hold —
// "Acme · viewer" — so a person switching between a full membership and a limited one can
// see which they are in.
export function TenantChip() {
  const tenant = useCurrentTenant();
  const logo = useBrandingLogoSrc(tenant?.branding?.logo);
  const { t } = useTranslation('members');
  const { claims } = useAuth();
  const refs = scopeRefs(scopeAnchorRefs(claims));
  const names = useScopeNames(refs);
  if (!tenant) return null;
  const limitedTo = refs.map((r) => scopeName(r, names)).join(', ');
  const roles = (claims?.roles ?? []).join(', ');
  const scopeLine = refs.length === 0 ? null : roles ? t('chipScope', { customers: limitedTo, roles }) : limitedTo;

  return (
    <div data-shot="tenant-chip" className="flex min-w-0 max-w-40 sm:max-w-72 items-center gap-1.5 rounded-md border border-border bg-card px-2 py-1 sm:gap-2 sm:px-2.5">
      {logo ? (
        <img src={logo} alt="" className="size-5 shrink-0 rounded object-contain sm:size-6" />
      ) : (
        <span className="flex size-5 shrink-0 items-center justify-center rounded bg-primary/10 text-primary sm:size-6">
          <Building2 className="size-3.5" />
        </span>
      )}
      <div className="min-w-0 text-sm leading-tight">
        {/* A phone has room for the name only. */}
        <span className="block truncate font-medium sm:hidden">{tenantName(tenant)}</span>
        <div className="max-sm:hidden [&>span]:grid [&>span]:gap-0"><TenantName token={tenant.token} name={tenant.name} /></div>
        {scopeLine && <small className="block truncate text-[11px] text-muted-foreground" data-shot="tenant-chip-scope">{scopeLine}</small>}
      </div>
    </div>
  );
}
