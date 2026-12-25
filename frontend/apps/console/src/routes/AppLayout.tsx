// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Outlet, useLocation } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { SidebarInset, SidebarPage, SidebarProvider, SidebarSkipLink, SidebarTrigger } from '@/components/ui/sidebar';
import { AppSidebar, navLeaves, useVisibleNav } from '@/routes/AppSidebar';
import { SearchButton } from '@/components/console-search/SearchButton';
import { TenantChip } from '@/routes/TenantChip';
import { TenantProvider } from '@/auth/TenantProvider';
import { useAuth } from '@/auth/AuthProvider';
import { CurrentUserProvider } from '@/auth/CurrentUserProvider';
import { ErrorBoundary } from '@/components/ui/error-boundary';
import { RouteSuspense } from '@/components/RouteSuspense';
import { BackLink } from '@/routes/common';

// Where a first path segment is not the name of its own `nav` text.
const SECTION: Record<string, string> = {
  '': 'home',
  basemap: 'map',
  locale: 'language',
  'tenant-security': 'security',
  events: 'eventHistory',
  explorer: 'apiExplorer',
  'automation-reviews': 'approvals',
};

/** The `nav` text for a first path segment, "device-types" -> `deviceTypes`: the sidebar's own words. */
export const sectionKey = (segment: string) =>
  SECTION[segment] ?? segment.replace(/-(.)/g, (_, letter: string) => letter.toUpperCase());

export default function AppLayout() {
  const { claims } = useAuth();
  const { pathname } = useLocation();
  const { t } = useTranslation('nav');
  const segments = pathname.split('/').filter(Boolean);
  const seg0 = segments[0] ?? '';
  const title = t(sectionKey(seg0), { defaultValue: '' });
  // On a detail page the header carries a back-link to its list, labeled with the list's name.
  // Updates holds three lists of its own, and a dashboard has its own way back, which asks about
  // unsaved edits first.
  const depth = seg0 === 'updates' ? 2 : 1;
  const back = segments.length > depth && seg0 !== 'dashboards'
    ? { to: `/${segments.slice(0, depth).join('/')}`, label: depth === 2 ? t(segments[1]) : title }
    : null;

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
      <SidebarSkipLink />
      <AppSidebar nav={nav} />
      <SidebarInset className="min-w-0">
        <header className="flex min-h-14 shrink-0 items-center gap-1 border-b border-border px-3 py-1 sm:px-4">
          <SidebarTrigger className="-ml-1 h-9 w-9" />
          <span className="min-w-0 truncate text-sm font-semibold text-foreground sm:text-base">{title}</span>
          <div className="ml-auto flex min-w-0 items-center gap-2 sm:gap-3">
            {back && (
              <div className="shrink-0">
                <BackLink to={back.to}>{back.label}</BackLink>
              </div>
            )}
            <SearchButton pages={navLeaves(nav)} tenant />
            <TenantChip />
          </div>
        </header>
        <SidebarPage>
          {/* Key the boundary by route so a page crash auto-clears on navigation. */}
          <ErrorBoundary key={pathname}>
            <RouteSuspense>
              <Outlet />
            </RouteSuspense>
          </ErrorBoundary>
        </SidebarPage>
      </SidebarInset>
    </SidebarProvider>
  );
}
