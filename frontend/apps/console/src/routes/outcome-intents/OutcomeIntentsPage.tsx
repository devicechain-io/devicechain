// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Plus } from 'lucide-react';
import { useAuth } from '@/auth/AuthProvider';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/components/ui/data-table';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { PageShell } from '@/components/ui/page-shell';
import { listOutcomeIntents } from '@/lib/api/outcome-intents';
import { listOutcomeRuns } from '@/lib/api/outcome-runs';
import { formatDateTime, formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { outcomeAccess } from './access';
import { usePolledReload } from './action';
import { StageBadge } from './parts';
import { formatScaled, readRule } from './spec';
import { stageOf, TRIAL_MINUTES } from './state';
import { StopPanel } from './StopPanel';

const COLUMNS = ['colIntent', 'colState', 'device', 'wantedRange', 'colTrial', 'colPublished'] as const;

/** Every published outcome intent, and first of all what can be stopped right now. */
export default function OutcomeIntentsPage() {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  const access = outcomeAccess(claims);
  const [tick, reload] = usePolledReload();
  const [cursors, setCursors] = useState<string[]>([]);
  const after = cursors[cursors.length - 1];
  const list = useQuery(() => access.read ? listOutcomeIntents({ after }) : Promise.resolve(null), [tick], [after, access.read]);
  const runs = useQuery(() => access.runs ? listOutcomeRuns() : Promise.resolve(null), [tick], [access.runs]);
  const known = runs.data && !runs.error ? runs.data.rows : null;

  return <PageShell title={t('title')} description={t('description')} banner="devices"
    action={access.create && <Button asChild><Link to="new"><Plus />{t('create')}</Link></Button>}>
    <div className="space-y-4">
      {access.stop && <StopPanel runs={runs.data?.rows} version={tick} linked={access.read} onStopped={reload} />}
      {access.superuser && <p className="text-sm text-muted-foreground">{t('superuserCreate')}</p>}
      {!access.read ? <p className="text-sm text-muted-foreground">{t('stopOnly')}</p> : <>
        {list.error && <ErrorState description={list.data ? t('staleRead', { reason: list.error }) : list.error} onRetry={list.refetch} />}
        {runs.error && <ErrorState description={t('runsFailed', { reason: runs.error })} onRetry={runs.refetch} />}
        {known && runs.data!.limited && <Notice><p>{t('runsLimited')}</p></Notice>}
        {list.data?.rows.length ? <DataTable>
          <DataTableHead>{COLUMNS.map(column => <DataTableHeaderCell key={column}>{t(column)}</DataTableHeaderCell>)}</DataTableHead>
          <DataTableBody>{list.data.rows.map(row => {
            const rule = readRule(row.spec);
            const own = known?.filter(run => run.token === row.token && run.version === row.version);
            return <DataTableRow key={`${row.token}@${row.version}`}>
              <DataTableCell>
                <Link className="font-medium text-primary hover:underline" to={`${encodeURIComponent(row.token)}?version=${row.version}`}>{row.token}</Link>
                <div className="text-xs text-muted-foreground">{t('version', { version: row.version })}</div>
              </DataTableCell>
              <DataTableCell className="whitespace-nowrap"><div className="flex flex-col items-start gap-1">
                {own ? <StageBadge stage={stageOf(row, own)} /> : runs.error && <><StageBadge stage={stageOf(row, [])} /><Badge variant="destructive">{t('runsUnknownTitle')}</Badge></>}
              </div></DataTableCell>
              <DataTableCell>{rule?.deviceToken ?? '—'}</DataTableCell>
              <DataTableCell className="whitespace-nowrap">{rule ? <>{t('range', { low: formatScaled(rule.low, rule.scale), high: `${formatScaled(rule.high, rule.scale)} ${rule.unit}` })}
                <div className="text-xs text-muted-foreground">{rule.measurement}</div></> : '—'}</DataTableCell>
              <DataTableCell className="whitespace-nowrap">{row.trial ? t('minutes', { covered: formatNumber(row.trial.coveredMinutes), total: formatNumber(TRIAL_MINUTES) }) : '—'}</DataTableCell>
              <DataTableCell>{formatDateTime(row.publishedAt)}<div className="text-xs text-muted-foreground">{row.publisher}</div></DataTableCell>
            </DataTableRow>;
          })}</DataTableBody>
        </DataTable> : list.loading && !list.data ? <LoadingState description={t('loading')} /> : !list.error && <EmptyState description={t('empty')} />}
        {(cursors.length > 0 || list.data?.nextCursor) && <div className="flex gap-2">
          <Button variant="outline" disabled={!cursors.length} onClick={() => setCursors(cursors.slice(0, -1))}>{t('previous')}</Button>
          <Button variant="outline" disabled={!list.data?.nextCursor} onClick={() => setCursors([...cursors, list.data!.nextCursor!])}>{t('next')}</Button>
        </div>}
      </>}
    </div>
  </PageShell>;
}
