// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useContext, type ReactNode } from 'react';
import type { QueryState } from '@/lib/hooks/use-query';
import { cn } from '@/lib/utils';
import { FreshEditor, QueryBoundary } from './query-boundary';
import { useAnnounceTitle, type PageParent } from './top-bar';

/** What a layout puts beside the title of the page it shows, after the page's own `titleAdornment`. */
export const TitleMarkContext = createContext<ReactNode>(null);

export interface PageShellProps {
  /** Page title in the sticky header. On a detail page also the end of the top bar's path. */
  title?: string;
  /** Where the top bar leads back to, when that is not the list the address belongs to. */
  parent?: PageParent;
  /**
   * Inline node rendered on the SAME line as the title, after it — the standard slot for
   * an entity's copyable token (see CopyToken). Kept apart from `description` (which sits
   * BELOW the title) so the token reads as part of the identity, not supporting copy.
   */
  titleAdornment?: ReactNode;
  /** Supporting copy below the title — string or ReactNode (e.g. badges) */
  description?: string | ReactNode;
  /**
   * Action buttons on the right of the header. Pass the buttons themselves — the shell
   * lays them out (right-aligned, gap between them, never shrunk by a long description).
   * Callers must NOT wrap them in their own flex row.
   */
  action?: ReactNode;
  /**
   * Category key for the muted background texture in the header, e.g. "devices".
   * Resolves to `/banners/banner-<key>-mask.png`, tinted by the foreground color
   * and laid at low opacity. Only set for top-level categories, not sub-items.
   */
  banner?: string;
  /** Fully custom header content (overrides title/description/action). Pass `title` too: the top bar shows it. */
  header?: ReactNode;
  /** Search and filters, one row above the list. The header `action` slot is for actions only. */
  filters?: ReactNode;
  /** Sticky strip shown below the main header — e.g. tabs + context-specific controls */
  subHeader?: ReactNode;
  /** Removes body padding and default overflow-auto; children manage their own layout */
  fullBleed?: boolean;
  /** Additional classes on the body container */
  bodyClassName?: string;
  /**
   * The read of the record this page edits. When refreshing it fails, the page says so with Retry,
   * and neither the header's actions nor the form can be used until it is read again.
   */
  query?: QueryState<unknown>;
  children: ReactNode;
}

export function PageShell({
  title,
  parent,
  titleAdornment,
  description,
  action,
  header,
  banner,
  subHeader,
  filters,
  fullBleed = false,
  bodyClassName,
  query,
  children,
}: PageShellProps) {
  const hasHeader = header || title;
  const mark = useContext(TitleMarkContext);
  useAnnounceTitle(title, parent);

  return (
    <div className="flex h-full min-w-0 flex-col">
      {hasHeader && (
        <div
          className={cn(
            'relative shrink-0 border-b border-border bg-background px-4 sm:px-6',
            // Keep the standard height when content fits. Dense headers grow with their actions,
            // using the space inside the app shell after the sidebar has taken its share.
            header ? 'py-4' : 'flex items-center py-4 sm:min-h-28',
          )}
        >
          {banner && (
            <>
              <div
                aria-hidden
                className="pointer-events-none absolute inset-0 bg-foreground opacity-[0.08] dark:opacity-[0.11]"
                style={{
                  WebkitMaskImage: `url(/banners/banner-${banner}-mask.png)`,
                  maskImage: `url(/banners/banner-${banner}-mask.png)`,
                  WebkitMaskSize: 'cover',
                  maskSize: 'cover',
                  WebkitMaskPosition: 'center',
                  maskPosition: 'center',
                }}
              />
              {/* Wash the texture out under the title/description on the left,
                  fading to the full pattern by the header's midpoint. Uses the
                  background color so it stays correct in both themes. */}
              <div
                aria-hidden
                className="pointer-events-none absolute inset-0"
                style={{
                  background:
                    'linear-gradient(to right, hsl(var(--background)) 0%, hsl(var(--background) / 0) 50%)',
                }}
              />
            </>
          )}
          <div className="relative w-full">
            {header ?? (
              <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
                <div className="min-w-0 flex-[1_1_18rem]">
                  <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                    <h1 className="min-w-0 wrap-anywhere text-2xl font-bold tracking-tight text-foreground">
                      {title}
                    </h1>
                    {titleAdornment}
                    {mark}
                  </div>
                  {description && (
                    typeof description === 'string'
                      ? <p className="mt-1 max-w-prose wrap-anywhere text-sm text-muted-foreground lg:max-w-none">{description}</p>
                      : <div className="mt-1 min-w-0 text-sm text-muted-foreground max-sm:[&>div.flex]:flex-wrap">{description}</div>
                  )}
                </div>
                {action && (
                  <div className="flex max-w-full flex-wrap items-center gap-2 [&>div]:max-w-full [&>div]:flex-wrap [&>div>button.w-full]:w-auto">
                    {query ? <FreshEditor query={query}>{action}</FreshEditor> : action}
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      )}
      {subHeader && (
        <div className="shrink-0 border-b border-border bg-background">
          {subHeader}
        </div>
      )}
      <div
        className={cn(
          'min-h-0 min-w-0 flex-1',
          fullBleed ? 'flex flex-col' : 'overflow-auto',
        )}
      >
        {fullBleed ? (
          children
        ) : (
          <div className={cn('mx-auto p-4 max-sm:w-full sm:p-6', bodyClassName)}>
            {filters && <div className="mb-4 flex flex-wrap items-center gap-2">{filters}</div>}
            {query ? <QueryBoundary query={query}><FreshEditor query={query}>{children}</FreshEditor></QueryBoundary> : children}
          </div>
        )}
      </div>
    </div>
  );
}
