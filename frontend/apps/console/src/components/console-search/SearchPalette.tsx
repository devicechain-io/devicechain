// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId, useRef, useState, type KeyboardEvent } from 'react';
import { ArrowRight, FileText, LockKeyhole, Moon, Plus, Search, ShieldCheck, Sun, type LucideIcon } from 'lucide-react';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { scopeAnchorRefs } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useTheme } from '@/components/ThemeProvider';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { AREA, useAreaStatus } from '@/lib/capabilities';
import { useDebouncedValue } from '@/lib/hooks/use-debounced-value';
import { useQuery } from '@/lib/hooks/use-query';
import { mayWrite } from '@/lib/scope';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/consoleSearch';
import type { SearchBatch } from './searchSources';

export interface SearchPage {
  href: string;
  labelKey: string;
  icon?: LucideIcon;
}

type Choice = {
  id: string;
  label: string;
  detail?: string;
  icon: LucideIcon;
  href?: string;
  theme?: 'light' | 'dark';
};

const AUTOCOMPLETE_MODE = 'list';
const OVERLAY_CLASS = 'bg-black/55';
// Words that find a page the way people describe it, not the way it is titled.
const PAGE_KEYWORDS: Record<string, string> = {
  '/device-profiles': 'keywordsDeviceProfiles',
  '/updates/artifacts': 'keywordsUpdates',
  '/updates/rollouts': 'keywordsUpdates',
};
const fold = (value: string) => value.normalize().toLowerCase();

export default function SearchPalette({
  pages,
  tenant,
  close,
  restoreFocus,
}: {
  pages: SearchPage[];
  tenant: boolean;
  close: () => void;
  restoreFocus: () => void;
}) {
  const { t } = useTranslation(['consoleSearch', 'nav', 'userMenu']);
  const navigate = useNavigate();
  const { claims, signInMethod, superuser, isIdentityAuthenticated } = useAuth();
  const { setTheme } = useTheme();
  const [input, setInput] = useState('');
  const [picked, setPicked] = useState<string | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const restoreOnClose = useRef(true);
  const snapshot = useRef<{ key: string; data: Promise<SearchBatch> } | null>(null);
  const listId = useId();
  const query = input.trim();
  const term = useDebouncedValue(query);
  const needle = fold(query);
  const matches = (value: string) => fold(value).includes(needle);
  const notifications = useAreaStatus(AREA.notificationManagement) !== 'absent';
  const ai = useAreaStatus(AREA.aiInferenceAdmin) !== 'absent';
  const optionalPages: Record<string, boolean> = {
    '/command-batches': useAreaStatus(AREA.commandDelivery) !== 'absent',
    '/connectors': useAreaStatus(AREA.outboundConnectors) !== 'absent',
    '/notification-policies': notifications,
    '/notification-channels': notifications,
    '/admin/ai-providers': ai,
    '/admin/ai-packaging': ai,
  };
  const visiblePages = pages.filter(({ href }) => optionalPages[href] !== false);
  const paths = tenant ? visiblePages.map(({ href }) => href).filter((href) => href !== '/') : [];
  const canWriteDevices = tenant && mayWrite(claims, 'device:write');
  const canWriteDashboards = tenant && mayWrite(claims, 'dashboard:write');
  const accessKey = JSON.stringify([claims?.tenant, claims?.username, scopeAnchorRefs(claims), paths, canWriteDashboards]);
  const { current, error } = useQuery(async () => {
    if (!term || paths.length === 0) return null;
    const { readSearchLists, RESULTS_PER_KIND } = await import('./searchSources');
    // Reuse the unfiltered pages only inside this open dialog and only for this
    // caller's current access. Filtered pages still follow the debounced input.
    if (snapshot.current?.key !== accessKey) {
      snapshot.current = { key: accessKey, data: readSearchLists(paths) };
    }
    const [indexed, filtered] = await Promise.all([snapshot.current.data, readSearchLists(paths, term)]);
    return { indexed, filtered, limit: RESULTS_PER_KIND };
  }, [term, accessKey], [accessKey]);
  const settled = query === term ? current : undefined;

  const dark = document.documentElement.classList.contains('dark');
  const actions: Choice[] = [
    ...(canWriteDashboards && paths.includes('/dashboards')
      ? [{ id: 'new-dashboard', label: t('newDashboard'), icon: Plus, href: '/dashboards?new=1' }] : []),
    ...(canWriteDevices && paths.includes('/devices')
      ? [{ id: 'new-device', label: t('newDevice'), icon: Plus, href: '/devices?new=1' }] : []),
    { id: 'theme', label: dark ? t('lightTheme') : t('darkTheme'), icon: dark ? Sun : Moon, theme: dark ? 'light' : 'dark' },
  ];
  const extraPages: SearchPage[] = [];
  if (tenant && signInMethod !== 'sso') {
    extraPages.push({ href: '/security', labelKey: 'userMenu:security', icon: LockKeyhole });
  }
  if (tenant && superuser && isIdentityAuthenticated) {
    extraPages.push({ href: '/admin', labelKey: 'userMenu:adminConsole', icon: ShieldCheck });
  }
  const pageLabel = (page: SearchPage) => t(page.labelKey.includes(':') ? page.labelKey : `nav:${page.labelKey}`);
  const pageChoices = [...visiblePages, ...extraPages].flatMap((page): Choice[] => {
    const label = pageLabel(page);
    if (!matches(label) && !matches(page.href) && !(PAGE_KEYWORDS[page.href] && matches(t(PAGE_KEYWORDS[page.href])))) return [];
    return [{ id: `page-${page.href}`, href: page.href, label, icon: page.icon ?? FileText }];
  });
  const groups = [
    { id: 'actions', label: t('actions'), choices: actions.filter((action) => matches(action.label) || (action.id === 'theme' && matches(t('switchTheme')))) },
    { id: 'pages', label: t('pages'), choices: query ? pageChoices : pageChoices.slice(0, 5) },
    ...((query && settled) ? visiblePages.flatMap((page) => {
      if (settled.filtered.refusedSearchPaths.has(page.href) || settled.indexed.refusedSearchPaths.has(page.href)) return [];
      const candidates = [
        ...(settled.filtered.rows[page.href] ?? []),
        ...(settled.indexed.rows[page.href] ?? []).filter((row) => matches(row.token) || matches(row.name ?? '')),
      ];
      const seen = new Set<string>();
      const choices = candidates.flatMap((row): Choice[] => {
        if (seen.has(row.token) || (page.href === '/dashboards' && !canWriteDashboards && row.publishedVersion == null)) return [];
        seen.add(row.token);
        const href = `${page.href}/${encodeURIComponent(row.token)}`;
        return [{ id: href, href, label: row.name || row.token, detail: row.name ? row.token : undefined, icon: page.icon ?? FileText }];
      }).slice(0, settled.limit);
      return [{ id: page.href, label: pageLabel(page), choices }];
    }) : []),
  ].filter((group) => group.choices.length > 0);
  const choices = groups.flatMap((group) => group.choices);
  const active = choices.find((choice) => choice.id === picked) ?? choices[0];
  const optionId = (choice: Choice) => `${listId}-${choice.id}`;
  const searching = Boolean(query && paths.length && (query !== term || (settled === undefined && !error)));
  const limited = Boolean(settled?.indexed.limited || settled?.filtered.limited);
  const unavailable = Boolean((query === term && error) || settled?.indexed.unavailable || settled?.filtered.unavailable);
  const status = searching ? t('searching')
    : unavailable ? t('unavailable')
    : limited ? t('limited')
    : choices.length === 0 ? t('empty')
    : '';

  const choose = (choice: Choice) => {
    restoreOnClose.current = choice.href === undefined;
    close();
    if (choice.href) navigate(choice.href);
    if (choice.theme) setTheme(choice.theme);
  };

  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    if (event.key === 'Enter' && active) {
      event.preventDefault();
      choose(active);
    }
    if ((event.key === 'ArrowDown' || event.key === 'ArrowUp') && active) {
      event.preventDefault();
      const delta = event.key === 'ArrowDown' ? 1 : -1;
      const next = choices[(choices.indexOf(active) + delta + choices.length) % choices.length];
      setPicked(next.id);
      document.getElementById(optionId(next))?.scrollIntoView({ block: 'nearest' });
    }
  };

  return (
    <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent
        aria-modal
        overlayClassName={OVERLAY_CLASS}
        className="top-[max(1rem,10dvh)] flex max-h-[calc(90dvh-1.25rem)] max-w-xl translate-y-0 flex-col gap-0 overflow-hidden rounded-xl p-0 shadow-2xl [&>button]:top-[1.125rem] [&>button]:flex [&>button]:size-7 [&>button]:items-center [&>button]:justify-center"
        onOpenAutoFocus={(event) => { event.preventDefault(); inputRef.current?.focus(); }}
        onCloseAutoFocus={(event) => { event.preventDefault(); if (restoreOnClose.current) restoreFocus(); }}
        onEscapeKeyDown={(event) => { if (event.isComposing) event.preventDefault(); }}
      >
        <DialogTitle className="sr-only">{t('title')}</DialogTitle>
        <DialogDescription className="sr-only">{t('instructions')}</DialogDescription>
        <div className="relative shrink-0 border-b px-4 py-2 pe-14 focus-within:border-ring/60">
          <Search aria-hidden className="pointer-events-none absolute start-5 top-1/2 size-5 -translate-y-1/2 text-muted-foreground" />
          <Input
            ref={inputRef}
            className="h-12 border-0 bg-transparent ps-9 shadow-none focus-visible:ring-0 focus-visible:ring-offset-0 md:text-base"
            role="combobox"
            aria-label={t('title')}
            aria-autocomplete={AUTOCOMPLETE_MODE}
            aria-expanded={choices.length > 0}
            aria-controls={choices.length > 0 ? listId : undefined}
            aria-activedescendant={active ? optionId(active) : undefined}
            autoComplete="off"
            maxLength={85}
            placeholder={t('placeholder')}
            value={input}
            onChange={(event) => { setInput(event.target.value); setPicked(null); }}
            onKeyDown={onKeyDown}
          />
        </div>
        <div className="min-h-0 overflow-y-auto overscroll-contain p-2">
          {groups.length > 0 && <div id={listId} role="listbox" aria-label={t('results')}>
            {groups.map((group) => (
              <div key={group.id} role="group" aria-label={group.label} className="pb-1">
                <div aria-hidden="true" className="px-2.5 pb-1 pt-2 text-xs font-semibold text-muted-foreground">{group.label}</div>
                {group.choices.map((choice) => (
                  <div
                    key={choice.id}
                    id={optionId(choice)}
                    role="option"
                    aria-selected={choice.id === active?.id}
                    className={cn('group flex min-h-10 cursor-pointer items-center gap-3 rounded-md px-2.5 py-1.5 text-sm hover:bg-accent',
                      choice.id === active?.id && 'bg-primary/10 text-foreground hover:bg-primary/10')}
                    onMouseDown={(event) => event.preventDefault()}
                    onClick={() => choose(choice)}
                  >
                    <choice.icon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                    {/* The active row, and every row on touch (no hover, and a tap opens it), shows its text in full. */}
                    <span className={cn('min-w-0 flex-1 *:block', choice.id === active?.id ? '*:wrap-anywhere' : '*:truncate [@media(hover:none)]:*:whitespace-normal [@media(hover:none)]:*:wrap-anywhere')}>
                      <span className="font-medium">{choice.label}</span>
                      {choice.detail && <span className={cn('font-mono text-xs', choice.id === active?.id ? 'text-foreground' : 'text-muted-foreground group-hover:text-foreground')}>{choice.detail}</span>}
                    </span>
                    {choice.id === active?.id && <ArrowRight aria-hidden className="size-4 shrink-0 text-muted-foreground" />}
                  </div>
                ))}
              </div>
            ))}
          </div>}
        </div>
        <div role="status" className={status ? 'shrink-0 px-4 py-2 text-sm text-muted-foreground' : 'sr-only'}>
          {status || (query && t('resultsReady'))}
        </div>
        <div aria-hidden="true" className="hidden shrink-0 gap-4 border-t bg-muted/40 px-4 py-2 text-xs text-muted-foreground sm:flex">
          <span>{t('moveKeys')}</span>
          <span>{t('openKey')}</span>
          <span className="ms-auto">{t('closeKey')}</span>
        </div>
      </DialogContent>
    </Dialog>
  );
}
