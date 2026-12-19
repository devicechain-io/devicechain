// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Outlet, useLocation } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { SidebarInset, SidebarProvider, SidebarTrigger } from '@/components/ui/sidebar';
import { AppSidebar, navLeaves, useVisibleNav } from '@/routes/AppSidebar';
import { SearchButton } from '@/components/console-search/SearchButton';
import { TenantChip } from '@/routes/TenantChip';
import { TenantProvider } from '@/auth/TenantProvider';
import { useAuth } from '@/auth/AuthProvider';
import { CurrentUserProvider } from '@/auth/CurrentUserProvider';
import { ErrorBoundary } from '@/components/ui/error-boundary';
import { RouteSuspense } from '@/components/RouteSuspense';
import { BackLink } from '@/routes/common';
import { cn } from '@/lib/utils';

// Title-case a route segment: "device-types" -> "Device Types". Fallback for a
// route not in NAV_SECTION_KEY below (a new page whose nav catalog entry hasn't
// been added yet) — it keeps such a page's top bar readable in English rather than
// blank while (b)'s sweep catches up.
function humanize(segment: string): string {
  return segment
    .split('-')
    .map((w) => w.charAt(0).toUpperCase() + w.slice(1))
    .join(' ');
}

// First-path-segment -> `nav` catalog key, so the top-bar title and back-link
// localize (ADR-066). A section's list AND its detail pages both read as the
// localized section name; the entity's own name is the big title in the page body.
// Fully localizing the English "<Singular> Detail" affordance needs number-aware
// rules and is deferred to the sweep (b) — until then a detail page's top bar shows
// the section name, not "<Thing> Detail".
export const NAV_SECTION_KEY: Record<string, string> = {
  '': 'home',
  devices: 'devices',
  'device-types': 'deviceTypes',
  'device-profiles': 'deviceProfiles',
  'provisioning-profiles': 'provisioningProfiles',
  integrations: 'integrations',
  'trust-anchors': 'trustAnchors',
  'device-groups': 'deviceGroups',
  'bulk-changes': 'bulkChanges',
  'maintenance-windows': 'maintenanceWindows',
  dashboards: 'dashboards',
  alarms: 'alarms',
  'alarm-maintenance': 'alarmMaintenance',
  approvals: 'approvals',
  'notification-policies': 'notificationPolicies',
  'notification-channels': 'notificationChannels',
  connectors: 'connectors',
  assets: 'assets',
  'asset-types': 'assetTypes',
  'asset-groups': 'assetGroups',
  customers: 'customers',
  'customer-types': 'customerTypes',
  'customer-groups': 'customerGroups',
  areas: 'areas',
  'area-types': 'areaTypes',
  'area-groups': 'areaGroups',
  geofences: 'geofences',
  facets: 'facets',
  browse: 'browse',
  audit: 'audit',
  branding: 'branding',
  basemap: 'map',
  locale: 'language',
  'tenant-security': 'security',
  members: 'members',
  'service-accounts': 'serviceAccounts',
  roles: 'roles',
  'command-batches': 'commandBatches',
  'ingest-failures': 'ingestFailures',
  events: 'eventHistory',
  explorer: 'apiExplorer',
  updates: 'updates',
};

export default function AppLayout() {
  const { claims } = useAuth();
  const { pathname } = useLocation();
  const { t } = useTranslation('nav');
  const segments = pathname.split('/').filter(Boolean);
  const seg0 = segments[0] ?? '';
  const navKey = NAV_SECTION_KEY[seg0];
  const sectionLabel = navKey ? t(navKey) : humanize(seg0);
  const title = seg0 === '' ? t('home') : sectionLabel;
  // On a detail page (>= 2 segments) the header carries a back-link to its list,
  // labeled with the localized section name (navigation kept separate from the
  // page content's own actions).
  const back = segments.length >= 2 ? { to: `/${seg0}`, label: sectionLabel } : null;

  // Identity changes must drop tenant configuration, current-user data, and page form state.
  return (
    <TenantProvider key={`${claims?.tenant ?? ''}:${claims?.username ?? ''}`}>
      <CurrentUserProvider>
        <TenantShell title={title} back={back} />
      </CurrentUserProvider>
    </TenantProvider>
  );
}

function TenantShell({ title, back }: { title: string; back: { to: string; label: string } | null }) {
  const { pathname } = useLocation();
  const nav = useVisibleNav();
  return (
    <SidebarProvider>
      <AppSidebar nav={nav} />
      <SidebarInset className="min-w-0">
        <header className="flex h-14 shrink-0 items-center gap-1 border-b border-border px-3 sm:px-4">
          <SidebarTrigger className="-ml-1 h-9 w-9" />
          {/* On a phone a detail page shows its back link, which names the same section, instead. */}
          <span className={cn('min-w-0 truncate text-sm font-semibold text-foreground sm:text-base', back && 'max-sm:hidden')}>{title}</span>
          <div className="ml-auto flex min-w-0 items-center gap-2 sm:gap-3">
            {back && (
              <div className="shrink-0 [&>a]:min-h-8 [&>a]:min-w-7 [&>a]:justify-center">
                <BackLink to={back.to}>{back.label}</BackLink>
              </div>
            )}
            <SearchButton pages={navLeaves(nav)} tenant />
            <TenantChip />
          </div>
        </header>
        <div data-shot="page" className="app-gradient flex min-h-0 flex-1 flex-col">
          {/* Key the boundary by route so a page crash auto-clears on navigation. */}
          <ErrorBoundary key={pathname}>
            <RouteSuspense>
              <Outlet />
            </RouteSuspense>
          </ErrorBoundary>
        </div>
      </SidebarInset>
    </SidebarProvider>
  );
}
