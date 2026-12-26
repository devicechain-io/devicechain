// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useContext, useEffect } from 'react';
import { ArrowLeft } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { TruncatedText } from './tooltip';

/** The way back from a record that belongs to another record, not to a list of the sidebar. */
export interface PageParent { to: string; label: string }

/** Set by a layout; the page's `PageShell` tells it the title, which on a detail page is the record. */
export const PageTitleContext = createContext<((title?: string, parent?: PageParent) => void) | null>(null);

export function useAnnounceTitle(title: string | undefined, parent?: PageParent) {
  const announce = useContext(PageTitleContext);
  const { to, label } = parent ?? {};
  useEffect(() => {
    announce?.(title, to && label ? { to, label } : undefined);
    return () => announce?.(undefined);
  }, [announce, title, to, label]);
}

/**
 * Where the page is: section, list, record. The list is the way back from a record; on a phone it is
 * all there is room for. Leave `to` out where the page has its own way back.
 */
export function TopBarPath({ section, list, to, record }: { section?: string; list: string; to?: string; record?: string }) {
  const { t } = useTranslation('nav');
  return (
    <nav aria-label={t('path')} className="flex min-w-0 items-center gap-2 text-sm text-muted-foreground">
      {section && section !== list && <><span className="whitespace-nowrap max-lg:hidden">{section}</span><span aria-hidden className="max-lg:hidden">/</span></>}
      {to ? (
        <Link to={to} className="inline-flex min-h-8 min-w-0 items-center gap-1 text-primary underline-offset-4 hover:underline max-sm:min-h-10 max-sm:min-w-10">
          <ArrowLeft size={14} aria-hidden className="shrink-0 sm:hidden" />
          <span className="truncate">{list}</span>
        </Link>
      ) : (
        <span className={record ? 'whitespace-nowrap max-sm:hidden' : 'truncate font-semibold text-foreground'}>{list}</span>
      )}
      {record && <><span aria-hidden className="max-sm:hidden">/</span><TruncatedText className={to ? 'font-semibold text-foreground max-sm:hidden' : 'font-semibold text-foreground'}>{record}</TruncatedText></>}
    </nav>
  );
}
