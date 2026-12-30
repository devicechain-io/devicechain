// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useCallback, useState } from 'react';
import { Outlet, useLocation } from 'react-router-dom';
import { viewerKey } from '@devicechain/client';
import { useTranslation } from 'react-i18next';
import { SidebarInset, SidebarPage, SidebarProvider, SidebarSkipLink, SidebarTrigger } from '@/components/ui/sidebar';
import { AppSidebar, isLeaf, NAV, navLeaves, useVisibleNav } from '@/routes/AppSidebar';
import { PageTitleContext, TopBarPath, type PageParent } from '@/components/ui/top-bar';
import { SearchButton } from '@/components/console-search/SearchButton';
import { AssistantButton } from '@/routes/assistant/AssistantButton';
import { TenantChip } from '@/routes/TenantChip';
import { TenantProvider } from '@/auth/TenantProvider';
import { useAuth } from '@/auth/AuthProvider';
import { CurrentUserProvider } from '@/auth/CurrentUserProvider';
import { ErrorBoundary } from '@/components/ui/error-boundary';
import { RouteSuspense } from '@/components/RouteSuspense';
import { TitleMarkContext } from '@/components/ui/page-shell';
import { FavouriteButton } from '@/routes/favourites/FavouriteButton';
import { FavouritesContext, pageKey, useFavouritePins } from '@/routes/favourites/useFavourites';

/** Where an address is in the sidebar: its section, its list, and whether it is a record of that list. */
export function placeOf(pathname: string) {
  // A review has no list of its own; it is reached from a device profile, which its page names once read.
  const path = pathname.replace(/^\/automation-reviews/, '/device-profiles');
  for (const node of NAV) {
    const list = navLeaves([node]).find(({ href }) => path === href || path.startsWith(`${href}/`));
    if (list) return { section: isLeaf(node) ? undefined : node.labelKey, list, detail: path !== list.href };
  }
  return null;
}

export default function AppLayout() {
  const { claims } = useAuth();
  // A change of person or of their rights must drop tenant configuration, current-user data,
  // and page form state. An ordinary refresh keeps the key, and with it unsaved work.
  return (
    <TenantProvider key={viewerKey(claims)}>
      <CurrentUserProvider>
        <TenantShell />
      </CurrentUserProvider>
    </TenantProvider>
  );
}

function TenantShell() {
  const { t } = useTranslation('nav');
  const [{ title, parent }, setPage] = useState<{ title?: string; parent?: PageParent }>({});
  const announce = useCallback((title?: string, parent?: PageParent) => setPage({ title, parent }), []);
  const { pathname } = useLocation();
  const nav = useVisibleNav();
  const place = placeOf(pathname);
  const favourites = useFavouritePins();
  // A page can be pinned when it is a sidebar entry this person sees; a record has a star of its own.
  const page = place && !place.detail && navLeaves(nav).some(({ href }) => href === place.list.href) ? pageKey(place.list.href) : null;
  return (
    <FavouritesContext value={favourites}>
    <SidebarProvider>
      <SidebarSkipLink />
      <AppSidebar nav={nav} />
      <SidebarInset className="min-w-0">
        <header className="flex min-h-14 shrink-0 items-center gap-1 border-b border-border px-3 py-1 sm:px-4">
          <SidebarTrigger className="-ml-1 h-9 w-9" />
          {place && (
            <TopBarPath
              section={place.section && t(place.section)}
              list={parent?.label ?? t(place.list.labelKey)}
              // A dashboard has its own way back, which asks about unsaved edits first.
              to={parent?.to ?? (place.detail && place.list.href !== '/dashboards' ? place.list.href : undefined)}
              record={place.detail ? title : undefined}
            />
          )}
          <div className="ml-auto flex min-w-0 items-center gap-2 sm:gap-3">
            <AssistantButton />
            <SearchButton pages={navLeaves(nav)} tenant />
            <TenantChip />
          </div>
        </header>
        <SidebarPage>
          {/* Key the boundary by route so a page crash auto-clears on navigation. */}
          <ErrorBoundary key={pathname}>
            <RouteSuspense>
              <TitleMarkContext value={page && <FavouriteButton kind="PAGE" id={page} />}>
                <PageTitleContext value={announce}><Outlet /></PageTitleContext>
              </TitleMarkContext>
            </RouteSuspense>
          </ErrorBoundary>
        </SidebarPage>
      </SidebarInset>
    </SidebarProvider>
    </FavouritesContext>
  );
}
