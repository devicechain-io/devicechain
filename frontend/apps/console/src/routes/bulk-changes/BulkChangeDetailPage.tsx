// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useAuth } from '@/auth/AuthProvider';
import { tenantSession } from '@/auth/tenantSession';
import { bulkAccess } from './access';
import { ChangeControls, StartReady } from './ChangeControls';
import { ContractSummary } from './ContractSummary';
import { Disclosure } from '@/components/ui/disclosure';
import { useChangeAction } from './ChangeAction';
import { useState, type ReactNode } from 'react';
import { useParams } from 'react-router-dom';
import { RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { CopyToken } from '@/components/ui/copy-token';
import { NotFoundState } from '@/components/ui/pending-page';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { getBulkChange, getBulkChangeContract, COMMANDS_KIND, OTA_KIND, type BulkChange } from '@/lib/api/bulk-changes';
import { formatDateTime, formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { parseJsonObject } from '@/lib/utils';
import { ReviewFrame, useEmbedded, useReviewChanged } from '@/routes/approvals/ReviewFrame';
import { BulkChangeLines } from './BulkChangeLines';
import { WavePlan } from './WavePlan';

const COUNT_GROUPS = [
  { label: 'posting', counts: ['planned', 'retrying', 'posted', 'refused', 'skipped', 'cancelled'] },
  { label: 'settlement', counts: ['awaitingEvidence', 'confirmed', 'serverApplied', 'failed', 'superseded', 'ambiguous', 'resolved'] },
] as const;

export default function BulkChangeDetailPage() {
  const { token = '' } = useParams();
  return <BulkChangeReview key={token} token={token} />;
}

/** One bulk change with its controls, on its own page or in the approvals inbox. */
export function BulkChangeReview({ token }: { token: string }) {
  const { t } = useTranslation('bulkChanges');
  const [refresh, setRefresh] = useState(0);
  const { claims } = useAuth();
  const access = bulkAccess(claims);
  const action = useChangeAction();
  const embedded = useEmbedded();
  const changed = useReviewChanged();
  const reload = () => { action.clear(); setRefresh(value => value + 1); changed(); };
  const { data, current, loading, error, refetch } = useQuery(
    () => getBulkChange(token), [refresh], [tenantSession, access.otaRead, access.commandRead],
  );
  // A kind another service carries out is read and operated under that service's grants as well.
  const grants = (kind?: string) => kind === OTA_KIND ? { read: access.otaRead, operate: access.otaOperate }
    : kind === COMMANDS_KIND ? { read: access.commandRead, operate: access.commandOperate }
      : { read: access.read, operate: access.operate };
  const change = data && !grants(data.kind).read && data.kind !== 'config.set' ? null : data;
  const supported = current?.targetKind === 'DEVICE_LIST' &&
    (current.kind === 'config.set' || ([OTA_KIND, COMMANDS_KIND].includes(current.kind) && grants(current.kind).read));
  const { operate } = grants(current?.kind);
  // An intent starts its own changes, and the server refuses to start or resume one by hand. It can still be stopped.
  const byIntent = !!current?.initiator.startsWith('intent:');
  const ready = supported && operate && !byIntent && current.dispatch === 'READY';
  const contract = change && <BulkChangeContract change={change} refresh={refresh}
    start={ready && <StartReady key={current.contractDigest} change={current} refresh={reload} action={action} />} />;
  const pacing = change?.holdCode === 'RATE_LIMIT';
  const facts = change && [
    [t('kind'), t(`kind_${change.kind}`, { defaultValue: change.kind })],
    [t('createdAt'), formatDateTime(change.createdAt)],
    [t('initiator'), change.initiator],
    [t('targetKind'), t(`targetKind_${change.targetKind}`, { defaultValue: change.targetKind })],
    [t('targetCount'), formatNumber(change.targetCount)],
  ];

  return (
    <ReviewFrame
      title={change?.name || token}
      titleAdornment={change && <CopyToken className="hidden lg:inline-flex" value={change.token} />}
      description={change && (
        <div className="flex flex-wrap gap-2">
          <Badge variant="secondary">{t('dispatchBadge', { state: t(`dispatch_${change.dispatch}`) })}</Badge>
          <Badge variant="outline">{t('evidenceBadge', { state: t(`evidence_${change.evidence}`) })}</Badge>
        </div>
      )}
      action={change && (
        <Button variant="outline" disabled={loading || action.busy} onClick={reload}>
          <RefreshCw /><span className="max-sm:sr-only">{t('refresh')}</span>
        </Button>
      )}
    >
      {error ? (
        <ErrorState description={t('detailError')} onRetry={refetch} />
      ) : change && facts ? (
        <div className="space-y-4">
          <dl className="flex flex-wrap gap-x-6 gap-y-2 rounded-md border p-4 text-sm">
            <div className="w-full min-w-0 lg:hidden">
              <dt className="break-words font-medium">{change.name}</dt>
              <dd className="mt-1"><CopyToken value={change.token} className="max-w-full" /></dd>
            </div>
            {facts.map(([label, value]) => (
              <div className="min-w-0 break-words" key={label}>
                <dt className="text-muted-foreground">{label}</dt>
                <dd>{value}</dd>
              </div>
            ))}
          </dl>
          {ready && contract}
          {action.feedback}
          {supported && access.stop && <ChangeControls key={String(operate)}
            change={current} refresh={reload} action={action} operate={operate} byIntent={byIntent} />}
          {current && byIntent && ['READY', 'RUNNING', 'PAUSED'].includes(current.dispatch) && <p className="text-sm text-muted-foreground">{t('byIntent')}</p>}
          {/* The inbox opens a change that has yet to start: it has no progress to show. */}
          {!embedded && <>
          <section className="space-y-2 rounded-md border p-4">
            <h2 className="text-base font-semibold">{t('executor')}</h2>
            <div className="flex flex-wrap gap-2">
              {(!pacing || change.executor !== 'HELD') && (
                <Badge variant="outline">{t(`executor_${change.executor}`)}</Badge>
              )}
              {pacing && <Badge variant="outline" className="text-muted-foreground">{t('rateLimitPacing')}</Badge>}
            </div>
            {pacing && <p className="text-sm text-muted-foreground">{t('rateLimitPacingDescription')}</p>}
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
                  <dt className="text-muted-foreground">{t('lastErrorCode')}</dt>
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
                  {counts.map((state) => {
                    const count = change.progress[state];
                    return count == null ? null : (
                      <div key={state}>
                        <dt className="text-muted-foreground">{t(`count_${state}`)}</dt>
                        <dd className="tabular-nums">{formatNumber(count)}</dd>
                      </div>
                    );
                  })}
                </dl>
              </div>
            ))}
          </section>
          </>}
          {!ready && contract}
          <BulkChangeLines token={token} refresh={refresh} kind={change.kind} />
        </div>
      ) : loading ? (
        <LoadingState description={t('loadingDetail')} />
      ) : (
        <NotFoundState id={token} />
      )}
    </ReviewFrame>
  );
}

function BulkChangeContract({ change, refresh, start }: { change: BulkChange; refresh: number; start: ReactNode }) {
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
          <>
            <ContractSummary contract={contract} devices={change.targetCount} />
            <Disclosure summary={t('contractJson')}>
              <pre className="mt-2 max-h-80 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-3 text-xs" tabIndex={0}>
                {Object.keys(contract).length ? JSON.stringify(contract, null, 2) : body}
              </pre>
            </Disclosure>
          </>
        ) : (
          <p className="text-sm text-muted-foreground">{t('contractUnavailable')}</p>
        )}
        {digest && body && start}
      </section>
      {change.kind !== OTA_KIND && <WavePlan waveSizes={contract.waveSizes} loading={Boolean(digest && loading)} />}
    </>
  );
}
