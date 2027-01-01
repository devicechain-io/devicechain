// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/alarmOwners';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { ErrorState } from '@/components/ui/error-state';
import { Sheet, SheetContent, SheetDescription, SheetTitle } from '@/components/ui/sheet';
import { ownerHistory } from '@/lib/api/alarm-owners';
import { useQuery } from '@/lib/hooks/use-query';
import { formatTime } from '@/lib/utils';

export interface HistoryAlarm {
  token: string;
  label: string;
}

export function OwnerHistory({ alarm, members, close }: {
  alarm: HistoryAlarm;
  members: boolean;
  close: () => void;
}) {
  const { t } = useTranslation('alarmOwners');
  return <Sheet open onOpenChange={open => { if (!open) close(); }}>
    <SheetContent className="w-full overflow-y-auto wrap-anywhere">
      <SheetTitle className="pe-8">{t('history')}</SheetTitle>
      <SheetDescription>{alarm.label}</SheetDescription>
      <HistoryPage token={alarm.token} members={members} after={null} />
    </SheetContent>
  </Sheet>;
}

// Each cursor owns its own read and retry. Older pages append without reloading
// the newer entries or depending on the current alarm list.
function HistoryPage({ token, members, after }: { token: string; members: boolean; after: string | null }) {
  const { t } = useTranslation('alarmOwners');
  const [more, setMore] = useState(false);
  const { current: page, error, refetch } = useQuery(() => ownerHistory(token, after, members), [token, after, members]);
  if (error) return <ErrorState description={t('historyFailed')} onRetry={refetch} />;
  if (!page) return <p role="status">{t('common:loading')}</p>;
  if (!after && !page.results.length) return <p className="mt-4">{t('noChanges')}</p>;
  // A redacted reference is not evidence that the alarm was vacant.
  const name = (ref: string | null, visible: boolean) =>
    ref ? page.names.get(ref) || t('anonymous') : visible ? t('nobody') : t('anonymous');
  return <>
    <ol className="divide-y text-sm">
      {page.results.map(row => {
        const visible = members && !!row.actor;
        const from = name(row.previousOwner, visible);
        const to = name(row.newOwner, visible);
        return <li className="py-3" key={JSON.stringify([row.cycleId, row.revision])}>
          <p>{t('handoff', { from, to })}</p>
          <p className="text-muted-foreground">{t('by', {
            actor: (row.actor && page.names.get(row.actor)) || t('someone'), time: formatTime(row.changedAt),
          })}</p>
        </li>;
      })}
    </ol>
    {page.hasMore && page.endCursor && (more
      ? <HistoryPage token={token} members={members} after={page.endCursor} />
      : <Button variant="outline" onClick={() => setMore(true)}>{t('more')}</Button>)}
  </>;
}
