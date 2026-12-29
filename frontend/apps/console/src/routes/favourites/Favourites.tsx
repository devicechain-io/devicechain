// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useRef } from 'react';
import { Cpu, FileQuestion, LayoutDashboard, X, type LucideIcon } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { DataTableLink } from '@/components/ui/data-table';
import { ErrorState } from '@/components/ui/error-state';
import { IconButton } from '@/components/ui/icon-button';
import { LoadingState } from '@/components/ui/loading-state';
import { RecordCell } from '@/components/ui/record-cell';
import { Skeleton } from '@/components/ui/skeleton';
import { useToast } from '@/components/ui/toast';
import { recordName } from '@/lib/record-name';
import type { navLeaves } from '@/routes/AppSidebar';
import { errMessage } from '@/routes/common';
import { pageKey, useFavouriteRecords, useFavourites, type Favourite, type Favourites as Pins } from './useFavourites';

type Pages = ReturnType<typeof navLeaves>;

const RECORDS = {
  DEVICE: { icon: Cpu, path: '/devices/' },
  DASHBOARD: { icon: LayoutDashboard, path: '/dashboards/' },
} as const;

/** The open list. `pages` are the sidebar entries this person sees now: a pin of any other page is unavailable. */
export default function Favourites({ pages }: { pages: Pages }) {
  const favourites = useFavourites();
  if (favourites?.pins) return <FavouriteList pages={pages} pins={favourites.pins} set={favourites.set} />;
  return favourites?.error
    ? <ErrorState className="h-auto" description={favourites.error} onRetry={favourites.retry} />
    : <LoadingState className="h-16" />;
}

function FavouriteList({ pages, pins, set }: { pages: Pages; pins: Favourite[]; set: Pins['set'] }) {
  const { t } = useTranslation('nav');
  const { toast } = useToast();
  const list = useRef<HTMLDivElement>(null);
  const { current: records, error: unread, refetch } = useFavouriteRecords(pins);
  const failure = unread ?? [records?.DEVICE.error, records?.DASHBOARD.error].find((error) => error !== undefined);

  const remove = async (pin: Favourite) => {
    try {
      await set(pin, false);
      // The button that had the focus is gone with its row.
      list.current?.focus();
    } catch (err) {
      toast(errMessage(err), 'error');
    }
  };

  const row = (pin: Favourite) => {
    let Icon: LucideIcon = FileQuestion;
    let name: string | undefined;
    let link;
    if (pin.kind === 'PAGE') {
      const page = pages.find(({ href }) => pageKey(href) === pin.key);
      if (page) {
        Icon = page.icon;
        name = t(page.labelKey);
        link = <DataTableLink to={page.href} className="font-medium">{name}</DataTableLink>;
      }
    } else {
      const { icon, path } = RECORDS[pin.kind];
      Icon = icon;
      const answer = records?.[pin.kind];
      // Nothing is said of a record that could not be read: the failure below the list says it.
      if (unread || answer?.error) return null;
      if (!answer) return <li key={pin.kind + pin.key} className="flex min-h-10 items-center px-2"><Skeleton className="h-4 w-40" /></li>;
      const record = answer.records.get(pin.key);
      if (record) {
        name = recordName(record);
        link = <RecordCell record={record} to={path + encodeURIComponent(record.token)} />;
      }
    }
    return (
      <li key={pin.kind + pin.key} className="flex min-h-10 items-center gap-2 px-2 text-sm">
        <Icon size={16} aria-hidden className="shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 wrap-anywhere">{link ?? <span className="text-muted-foreground">{t('favouriteUnavailable')}</span>}</span>
        <IconButton label={t('favouriteRemove', { name: name ?? t('favouriteUnavailable') })} onClick={() => void remove(pin)}>
          <X size={14} aria-hidden />
        </IconButton>
      </li>
    );
  };

  return (
    <div ref={list} tabIndex={-1} className="outline-none">
      {pins.length === 0
        ? <p className="px-2 pb-2 text-sm text-muted-foreground">{t('favouritesEmpty')}</p>
        : <ul className="max-h-[60dvh] overflow-y-auto">{pins.map(row)}</ul>}
      {failure !== undefined && (
        <ErrorState className="h-auto" description={typeof failure === 'string' ? failure : errMessage(failure)} onRetry={refetch} />
      )}
    </div>
  );
}
