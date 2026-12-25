// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Suspense, useCallback, useEffect, useRef, useState } from 'react';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { Search } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useLocation } from 'react-router-dom';
import { Button } from '@/components/ui/button';
import { isEditorSurfaceTarget } from '@/routes/dashboards/editor/editorShortcuts';
import type { SearchPage } from './SearchPalette';

const SearchPalette = lazy(() => import('./SearchPalette'));
const POPUP_ROLE = 'dialog';
const SEARCH_KEYS = 'Control+K Meta+K';

export function SearchButton({ pages, tenant = false }: { pages: SearchPage[]; tenant?: boolean }) {
  const { t } = useTranslation('nav');
  const { key } = useLocation();
  const [openedAt, setOpenedAt] = useState<string | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const previousFocus = useRef<HTMLElement | null>(null);
  const open = openedAt === key;

  const show = useCallback(() => {
    previousFocus.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setOpenedAt(key);
  }, [key]);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (open || event.defaultPrevented || event.isComposing || event.repeat ||
        event.altKey || event.shiftKey || !(event.ctrlKey || event.metaKey) ||
        event.key.toLowerCase() !== 'k' || !isEditorSurfaceTarget(event.target) ||
        document.querySelector('[data-console-shortcuts="editor"], [aria-modal="true"], [role="dialog"][data-state="open"]')) return;
      event.preventDefault();
      show();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, show]);

  const restoreFocus = () => {
    const previous = previousFocus.current;
    (previous && previous !== document.body && previous.isConnected ? previous : trigger.current)?.focus();
  };

  return (
    <>
      <Button
        ref={trigger}
        variant="outline"
        size="sm"
        className="shrink-0 gap-1.5 px-2 sm:px-3"
        type="button"
        aria-haspopup={POPUP_ROLE}
        aria-expanded={open}
        aria-keyshortcuts={SEARCH_KEYS}
        onClick={show}
      >
        <Search className="size-4" aria-hidden />
        <span className="sr-only sm:not-sr-only">{t('search')}</span>
        <kbd aria-hidden className="ms-2 hidden rounded border bg-muted px-1.5 py-0.5 font-sans text-[11px] leading-none text-muted-foreground md:inline">
          {/Mac|iPhone|iPad/.test(navigator.platform) ? t('searchMacKey') : t('searchKey')}
        </kbd>
      </Button>
      {open && (
        <Suspense fallback={null}>
          <SearchPalette pages={pages} tenant={tenant} close={() => setOpenedAt(null)} restoreFocus={restoreFocus} />
        </Suspense>
      )}
    </>
  );
}
