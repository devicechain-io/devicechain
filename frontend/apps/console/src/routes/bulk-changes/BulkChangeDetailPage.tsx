// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useParams } from 'react-router-dom';
import { RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { CopyToken } from '@/components/ui/copy-token';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { PageShell } from '@/components/ui/page-shell';
import { getBulkChange, getBulkChangeContract, type BulkChange } from '@/lib/api/bulk-changes';
import { formatDateTime, formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { parseJsonObject } from '@/lib/utils';
import { BulkChangeLines } from './BulkChangeLines';
import { WavePlan } from './WavePlan';

const COUNT_GROUPS = [
  { label: 'posting', counts: ['planned', 'posted', 'refused', 'skipped', 'cancelled'] },
  { label: 'settlement', counts: ['awaitingEvidence', 'confirmed', 'serverApplied', 'failed', 'superseded', 'ambiguous', 'resolved'] },
] as const;

export default function BulkChangeDetailPage() {
  const { token = '' } = useParams();
  return <BulkChangeDetail key={token} token={token} />;
}

function BulkChangeDetail({ token }: { token: string }) {
  const { t } = useTranslation('bulkChanges');
  const [refresh, setRefresh] = useState(0);
  const { data: change, loading, error, refetch } = useQuery(() => getBulkChange(token), [refresh]);
  const pacing = change?.holdCode === 'RATE_LIMIT';
  const retrying = change?.progress.retrying;
  const errorLabel = retrying != null && retrying > 0 ? 'currentErrorCode'
    : retrying === 0 || change?.progress.planned === 0 ? 'recoveredErrorCode'
    : 'lastErrorCode';
  const facts = change && [
    [t('kind'), t(`kind_${change.kind}`, { defaultValue: change.kind })],
    [t('createdAt'), formatDateTime(change.createdAt)],
    [t('initiator'), change.initiator],
    [t('targetKind'), t(`targetKind_${change.targetKind}`, { defaultValue: change.targetKind })],
    [t('targetCount'), formatNumber(change.targetCount)],
  ];

  return (
    <PageShell
      title={change?.name || token}
      titleAdornment={(
        <>
          <Badge variant="secondary">{t('preview')}</Badge>
          {change && <CopyToken value={change.token} />}
        </>
      )}
      description={change && (
        <div className="flex flex-wrap gap-2">
          <Badge variant="secondary">{t('dispatchBadge', { state: t(`dispatch_${change.dispatch}`) })}</Badge>
          <Badge variant="outline">{t('evidenceBadge', { state: t(`evidence_${change.evidence}`) })}</Badge>
        </div>
      )}
      action={change && (
        <Button variant="outline" disabled={loading} onClick={() => setRefresh((value) => value + 1)}>
          <RefreshCw />{t('refresh')}
        </Button>
      )}
    >
      {error ? (
        <ErrorState description={t('detailError')} onRetry={refetch} />
      ) : change && facts ? (
        <div className="space-y-4">
          <dl className="flex flex-wrap gap-x-6 gap-y-2 rounded-md border p-4 text-sm">
            {facts.map(([label, value]) => (
              <div key={label}>
                <dt className="text-muted-foreground">{label}</dt>
                <dd>{value}</dd>
              </div>
            ))}
          </dl>
          <section className="space-y-2 rounded-md border p-4">
            <h2 className="text-base font-semibold">{t('executor')}</h2>
            <div className="flex flex-wrap gap-2">
              {(!pacing || change.executor !== 'HELD') && (
                <Badge variant="outline">{t(`executor_${change.executor}`)}</Badge>
              )}
              {pacing && <Badge variant="outline" className="text-muted-foreground">{t('rateLimitPacing')}</Badge>}
            </div>
            <dl className="space-y-2 text-sm">
              {change.pauseReason && (
                <div><dt className="text-muted-foreground">{t('pauseReason')}</dt><dd>{change.pauseReason}</dd></div>
              )}
              {change.holdCode && !pacing && (
                <div><dt className="text-muted-foreground">{t('holdCode')}</dt><dd>{change.holdCode}</dd></div>
              )}
              {change.holdSince && (
                <div><dt className="text-muted-foreground">{t(pacing ? 'pacingSince' : 'holdSince')}</dt><dd>{formatDateTime(change.holdSince)}</dd></div>
              )}
              {change.lastProgressAt && (
                <div><dt className="text-muted-foreground">{t('lastProgressAt')}</dt><dd>{formatDateTime(change.lastProgressAt)}</dd></div>
              )}
              {change.lastErrorCode && (
                <div>
                  <dt className="text-muted-foreground">{t(errorLabel)}</dt>
                  <dd>
                    {change.lastErrorCode}
                    {change.lastErrorAt && (
                      <> · <time dateTime={change.lastErrorAt}>{formatDateTime(change.lastErrorAt)}</time></>
                    )}
                  </dd>
                </div>
              )}
            </dl>
          </section>
          <section className="space-y-3 rounded-md border p-4">
            <h2 className="text-base font-semibold">{t('progress')}</h2>
            {COUNT_GROUPS.map(({ label, counts }) => (
              <div key={label} className="space-y-1">
                <h3 className="text-sm font-medium">{t(label)}</h3>
                <dl className="flex flex-wrap gap-x-6 gap-y-2 text-sm">
                  {counts.map((state) => (
                    <div key={state}>
                      <dt className="text-muted-foreground">{t(`count_${state}`)}</dt>
                      <dd className="tabular-nums">{formatNumber(change.progress[state])}</dd>
                    </div>
                  ))}
                </dl>
              </div>
            ))}
          </section>
          <BulkChangeContract change={change} refresh={refresh} />
          <BulkChangeLines token={token} refresh={refresh} />
        </div>
      ) : loading ? (
        <LoadingState description={t('loadingDetail')} />
      ) : (
        <EmptyState description={t('notFound')} />
      )}
    </PageShell>
  );
}

function BulkChangeContract({ change, refresh }: { change: BulkChange; refresh: number }) {
  const { t } = useTranslation('bulkChanges');
  const { token, contractDigest: digest, contractVersion } = change;
  // A still-planning or abandoned snapshot may have no sealed contract row.
  // Requesting its non-null contract field would make the whole detail query fail.
  const { current: body, loading, error, refetch } = useQuery(
    () => digest ? getBulkChangeContract(token, digest) : Promise.resolve(null),
    [refresh],
    [token, digest],
  );
  const contract = parseJsonObject(body);
  return (
    <>
      <section className="space-y-2 rounded-md border p-4">
        <h2 className="text-base font-semibold">{t('contract')}</h2>
        <dl className="flex flex-wrap gap-x-6 gap-y-2 text-sm">
          <div>
            <dt className="text-muted-foreground">{t('contractVersion')}</dt>
            <dd>{formatNumber(contractVersion)}</dd>
          </div>
          <div className="min-w-0">
            <dt className="text-muted-foreground">{t('contractDigest')}</dt>
            <dd className="break-all font-mono">{digest || t('unavailable')}</dd>
          </div>
        </dl>
        {error ? (
          <ErrorState description={t('contractError')} onRetry={refetch} />
        ) : digest && loading ? (
          <LoadingState description={t('loadingContract')} />
        ) : body ? (
          <details>
            <summary className="cursor-pointer text-sm font-medium">{t('contractJson')}</summary>
            <pre className="mt-2 max-h-80 overflow-auto rounded-md bg-muted p-3 text-xs" tabIndex={0}>
              {Object.keys(contract).length ? JSON.stringify(contract, null, 2) : body}
            </pre>
          </details>
        ) : (
          <p className="text-sm text-muted-foreground">{t('contractUnavailable')}</p>
        )}
      </section>
      <WavePlan waveSizes={contract.waveSizes} loading={Boolean(digest && loading)} />
    </>
  );
}
