// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { GraphQLRequestError } from '@devicechain/client';
import {
  getReplay,
  listReplays,
  replayFailedEvents,
  type ReplayInput,
  type ReplayJob,
} from '@/lib/api/ingest-failures';
import { formatTime } from '@/lib/utils';
import { useQuery } from '@/lib/hooks/use-query';
import { newUuid } from '@/routes/admin/tenants/tenantAttempt';
import '@/i18n/lazy/ingestFailures';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { ErrorBanner } from '@/components/ui/error-banner';
import { SectionPanel } from '@/components/ui/section-panel';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
} from '@/components/ui/data-table';

const POLL_MS = 2000;

interface Props {
  /** The ticked failure ids. Empty means "whatever the filters match". */
  ids: string[];
  /** The page's filters as replay selectors, read when a preview starts. */
  filter: () => ReplayInput;
  /** Changes whenever the filters do. */
  filterKey: string;
  onClear: () => void;
}

/**
 * Preview, then replay exactly what was previewed. The page renders this only when the instance
 * says it accepts replays.
 */
export function ReplayPanel({ ids, filter, filterKey, onClear }: Props) {
  const { t } = useTranslation('ingestFailures');
  const confirm = useConfirm();
  const scope = ids.length > 0 ? ids.join(' ') : filterKey;
  // The previewed events and the request id they will be submitted under. A retry after a lost
  // answer reuses both, so it finds the first job instead of starting a second.
  const [previewed, setPreviewed] = useState<{ scope: string; input: ReplayInput; requestId: string } | null>(null);
  const [job, setJob] = useState<ReplayJob | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [jobsRevision, setJobsRevision] = useState(0);
  const jobs = useQuery(() => listReplays(), [jobsRevision]);
  // Only the newest action may write its answer: a slow preview must not replace a later one.
  const action = useRef(0);

  const run = async (load: () => Promise<ReplayJob | null>): Promise<ReplayJob | null> => {
    const mine = ++action.current;
    setBusy(true);
    setError(null);
    try {
      const result = await load();
      if (mine !== action.current) return null;
      setJob(result);
      if (!result) setError(t('replayGone'));
      return result;
    } catch (err) {
      if (mine === action.current) setError(err instanceof GraphQLRequestError ? err.message : t('replayUnknownError'));
      return null;
    } finally {
      if (mine === action.current) setBusy(false);
    }
  };

  // A preview answers for the events it was asked about; other events need their own.
  useEffect(() => {
    action.current++;
    setBusy(false);
    setPreviewed(null);
    setJob((j) => (j?.dryRun ? null : j));
  }, [scope]);

  const jobId = job && !job.dryRun && !job.complete ? job.id : null;
  useEffect(() => {
    if (!jobId) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const next = await getReplay(jobId);
        if (stopped) return;
        if (next) {
          setJob((j) => (j?.id === jobId ? next : j));
          if (next.complete) return setJobsRevision((n) => n + 1);
        }
      } catch {
        // The next poll asks again; the last known results stay on screen.
      }
      if (!stopped) timer = setTimeout(poll, POLL_MS);
    };
    timer = setTimeout(poll, POLL_MS);
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, [jobId]);

  const preview = async () => {
    const input: ReplayInput = ids.length > 0 ? { ids, limit: ids.length } : filter();
    const shown = await run(() => replayFailedEvents({ ...input, dryRun: true }));
    if (shown) {
      // The events themselves, never the filter again: by then it can match others.
      const previewedIds = shown.items.map((i) => i.failureId);
      setPreviewed({ scope, input: { ids: previewedIds, limit: Math.max(previewedIds.length, 1) }, requestId: newUuid() });
    }
  };

  const ready = previewed?.scope === scope ? previewed : null;
  const eligible = job?.dryRun === true && job.items.some((i) => i.status === 'WOULD_REPLAY');

  const submit = async () => {
    if (!ready) return;
    const ok = await confirm({
      title: t('replayConfirmTitle'),
      description: t('replayConfirm'),
      confirmLabel: t('replayAction'),
      destructive: false,
    });
    if (!ok) return;
    if (await run(() => replayFailedEvents({ ...ready.input, dryRun: false, requestId: ready.requestId }))) {
      setPreviewed(null);
      setJobsRevision((n) => n + 1);
    }
  };

  return (
    <SectionPanel className="mb-4" title={t('replayTitle')} description={t('replayDescription')} collapsible defaultCollapsed>
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="outline" size="sm" onClick={preview} disabled={busy}>
          {t('replayPreview')}
        </Button>
        <Button size="sm" onClick={submit} disabled={busy || !ready || !eligible}>
          {t('replayAction')}
        </Button>
        <span className="text-sm text-muted-foreground">
          {ids.length > 0 ? t('replayScopeSelected', { count: ids.length }) : t('replayScopeFilter')}
        </span>
        {ids.length > 0 && (
          <Button variant="ghost" size="sm" onClick={onClear}>
            {t('replayClear')}
          </Button>
        )}
      </div>
      {error && (
        <div className="mt-3">
          <ErrorBanner message={error} />
        </div>
      )}
      {job && (
        <div className="mt-4 space-y-2">
          <div className="flex flex-wrap items-center gap-2" role="status">
            <Badge variant="outline">{job.dryRun ? t('replayPreview') : job.id}</Badge>
            {job.counts.map((c) => (
              <Badge key={c.status} variant="secondary">{`${t(`replayStatus_${c.status}`)} · ${c.count}`}</Badge>
            ))}
            {!job.complete && !job.dryRun && <span className="text-sm text-muted-foreground">{t('replayRunning')}</span>}
          </div>
          {job.truncated && <p className="text-sm text-muted-foreground">{t('replayTruncated')}</p>}
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('replayColEvent')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colReason')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('replayColResult')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('replayColDetail')}</DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {job.items.map((item) => (
                <DataTableRow key={item.failureId}>
                  <DataTableCell className="font-mono text-xs">{item.failureId}</DataTableCell>
                  <DataTableCell>{item.originalReason ? t(`reason_${item.originalReason}`) : '—'}</DataTableCell>
                  <DataTableCell>{t(`replayStatus_${item.status}`)}</DataTableCell>
                  <DataTableCell className="text-muted-foreground">
                    {/* A code this console has no wording for is shown as it is. */}
                    {t(`replayDetail_${item.detailCode}`, { defaultValue: item.detailCode })}
                    {item.newReason ? ` ${t(`reason_${item.newReason}`)}` : ''}
                  </DataTableCell>
                </DataTableRow>
              ))}
            </DataTableBody>
          </DataTable>
        </div>
      )}
      {jobs.data && jobs.data.length > 0 && (
        <div className="mt-4">
          <h3 className="mb-2 text-sm font-semibold text-foreground">{t('replayRecent')}</h3>
          <ul className="space-y-1">
            {jobs.data.map((j) => (
              <li key={j.id} className="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
                <span>{formatTime(j.createdAt)}</span>
                <span>{t('replayBy', { name: j.requestedBy })}</span>
                {j.counts.map((c) => (
                  <Badge key={c.status} variant="outline">{`${t(`replayStatus_${c.status}`)} · ${c.count}`}</Badge>
                ))}
                <Button variant="ghost" size="sm" onClick={() => run(() => getReplay(j.id))} disabled={busy}>
                  {t('replayShow')}
                </Button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </SectionPanel>
  );
}
