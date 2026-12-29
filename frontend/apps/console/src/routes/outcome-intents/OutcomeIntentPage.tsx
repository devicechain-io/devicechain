// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { RefreshCw } from 'lucide-react';
import { useAuth } from '@/auth/AuthProvider';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { Detail } from '@/components/ui/detail-list';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { NotFoundState } from '@/components/ui/pending-page';
import { PageShell } from '@/components/ui/page-shell';
import { SectionPanel } from '@/components/ui/section-panel';
import { revokeIntentReview } from '@/lib/api/intent-approvals';
import { listOutcomeIntents, retireOutcomeIntent, type OutcomePublication } from '@/lib/api/outcome-intents';
import { formatDateTime } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { Digest } from '@/routes/approvals/ReviewFrame';
import { outcomeAccess } from './access';
import { useOutcomeAction, usePolledReload, usePreviewState, useRuns } from './action';
import { NextStep } from './NextStep';
import { Facts, RuleSummary, SafetyWarning, StageBadge, TrialFacts } from './parts';
import { RunHistory } from './RunHistory';
import { isOpen, reviewState, runState, stageOf } from './state';
import { StopPanel } from './StopPanel';

export default function OutcomeIntentPage() {
  const { token = '' } = useParams();
  return <OutcomeIntent key={token} token={token} />;
}

function OutcomeIntent({ token }: { token: string }) {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  const access = outcomeAccess(claims);
  const [params] = useSearchParams();
  const [tick, reload] = usePolledReload();
  const list = useQuery(() => access.read ? listOutcomeIntents({ token, first: 100 }) : Promise.resolve(null), [tick], [token, access.read]);
  const { runs, complete, settled, refetch } = useRuns(access.runs, tick, token);
  const preview = usePreviewState(access.create);
  const newest = list.data?.rows ?? [];
  const wanted = params.get('version');
  const listed = wanted ? newest.find(r => String(r.version) === wanted) : newest[0];
  // A version older than the ones listed is read by itself.
  const older = !listed && !!list.data?.nextCursor && /^[1-9]\d{0,8}$/.test(wanted ?? '') ? Number(wanted) : null;
  const single = useQuery(() => older ? listOutcomeIntents({ token, version: older, first: 1 }) : Promise.resolve(null), [tick], [token, older]);
  const row = listed ?? (older ? single.data?.rows[0] : undefined);
  const rows = row && !listed ? [...newest, row] : newest;
  const answered = !!list.current && (!older || !!single.current);
  const failure = list.error ?? (older ? single.error : null);
  const own = runs?.rows.filter(run => run.version === row?.version) ?? [];
  const stage = row && runs ? stageOf(row, own, complete) : undefined;
  const replaced = runs?.rows.filter(run => isOpen(run) && run.version < (newest[0]?.version ?? 0)) ?? [];

  return <PageShell title={token} banner="devices"
    description={row && stage && <div className="flex flex-wrap items-center gap-2">
      <Badge variant="outline">{t('version', { version: row.version })}</Badge><StageBadge stage={stage} />
    </div>}
    action={<Button variant="outline" disabled={list.loading} onClick={reload}><RefreshCw /><span className="max-sm:sr-only">{t('refresh')}</span></Button>}>
    <div className="space-y-4">
      {access.stop && <StopPanel token={token} runs={runs?.lastRead} version={tick} linked={access.read} onStopped={reload} />}
      {failure && <ErrorState description={row ? t('staleRead', { reason: failure }) : failure} onRetry={list.error ? list.refetch : single.refetch} />}
      {!access.read ? <p className="text-sm text-muted-foreground">{t('stopOnly')}</p>
        : row && runs && stage ? <>
          {replaced.map(run => <Notice key={run.reviewDigest}><p>{t('replacedOpen', { version: run.version })}</p><StageBadge stage={runState(run)} /></Notice>)}
          <NextStep key={row.version} row={row} stage={stage} runs={own} runsFailed={!!runs.failure} settled={answered && settled}
            preview={preview} onDone={reload} />
          {/* An offer shows the terms the device service holds. The same rule is not shown twice. */}
          {!(stage === 'offered' && own.some(run => run.state === 'OFFERED' && run.spec === row.spec)) && <SectionPanel title={t('rule')}><div className="space-y-4"><SafetyWarning /><RuleSummary spec={row.spec} /></div></SectionPanel>}
          {row.trial && <SectionPanel title={t('trial')} description={t('trialHelp')}><TrialFacts trial={row.trial} spec={row.spec} /></SectionPanel>}
          {row.approval && row.reviewedEvidence && <Review row={row} onDone={reload} />}
          {runs.failure && <ErrorState description={t('runsFailed', { reason: runs.failure })} onRetry={refetch} />}
          {!runs.failure && <RunHistory runs={runs.rows} limited={runs.limited} />}
          <Versions rows={rows} shown={row} more={!!list.data?.nextCursor} />
          <Retire row={row} open={own.some(isOpen)} unknown={stage === 'unknown'} settled={answered} onDone={reload} />
        </> : list.loading || row || older && single.loading ? <LoadingState description={t('loading')} /> : !failure && <NotFoundState id={token} />}
    </div>
  </PageShell>;
}

/** The latest review, with the trial exactly as it was frozen when the review was asked for. */
function Review({ row, onDone }: { row: OutcomePublication; onDone: () => void }) {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  const confirm = useConfirm();
  const { run, busy, failure } = useOutcomeAction();
  const approval = row.approval!;
  const state = reviewState(approval);
  return <SectionPanel title={t('review')} description={t('reviewHelp')} action={<Badge variant={state === 'approved' ? 'success' : 'secondary'}>{t(`review_${state}`)}</Badge>}>
    <div className="space-y-4">
      <Facts>
        <Detail label={t('askedBy')}>{t('byAt', { name: approval.requestedBy, when: formatDateTime(approval.requestedAt) })}</Detail>
        <Detail label={t('approvedBy')}>{approval.reviewers.join(', ') || t('nobody')}</Detail>
        {state === 'open' && <Detail label={t('reviewBy')}>{formatDateTime(approval.reviewBy)}</Detail>}
        {approval.expiresAt && <Detail label={t('approvalEnds')}>{formatDateTime(approval.expiresAt)}</Detail>}
        {approval.revokedAt && <Detail label={t('withdrawnAt')}>{formatDateTime(approval.revokedAt)}</Detail>}
        <Detail label={t('reviewDigest')}><Digest value={approval.digest} /></Detail>
      </Facts>
      <TrialFacts trial={row.reviewedEvidence!} spec={row.spec} />
      {failure && <ErrorBanner message={failure} />}
      {(state === 'open' || state === 'approved') && outcomeAccess(claims).retire && <Button variant="outline" className="text-destructive" disabled={busy}
        onClick={() => void run(async () => {
          if (!(await confirm({ title: t('withdrawTitle'), description: t('withdrawConfirm'), confirmLabel: t('withdraw') }))) return;
          await revokeIntentReview(row.token, approval.digest);
          onDone();
        })}>{t('withdraw')}</Button>}
    </div>
  </SectionPanel>;
}

function Versions({ rows, shown, more }: { rows: OutcomePublication[]; shown: OutcomePublication; more: boolean }) {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  return <SectionPanel title={t('versions')} action={outcomeAccess(claims).create && <Button variant="outline" asChild>
    <Link to={`/outcome-intents/new?from=${encodeURIComponent(shown.token)}`}>{t('newVersion')}</Link></Button>}>
    <ul className="space-y-2 text-sm">{rows.map(row => <li key={row.version} className="flex flex-wrap items-center gap-x-3 gap-y-1">
      {row.version === shown.version ? <span className="font-medium" aria-current="true">{t('version', { version: row.version })}</span>
        : <Link className="text-primary underline" to={`?version=${row.version}`}>{t('version', { version: row.version })}</Link>}
      <span className="text-muted-foreground">{t('publishedBy', { name: row.publisher, when: formatDateTime(row.publishedAt) })}</span>
      {row.retired && <Badge variant="outline">{t('stage_retired')}</Badge>}
    </li>)}</ul>
    {more && <p className="mt-2 text-sm text-muted-foreground">{t('versionsMore')}</p>}
  </SectionPanel>;
}

/** The end of a publication. It works with the Preview off as well. */
function Retire({ row, open, unknown, settled, onDone }: { row: OutcomePublication; open: boolean; unknown: boolean; settled: boolean; onDone: () => void }) {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  const confirm = useConfirm();
  const { run, busy, failure } = useOutcomeAction();
  if (row.retired || !outcomeAccess(claims).retire) return null;
  return <SectionPanel title={t('retireSection')} description={t(open ? 'retireOpen' : unknown ? 'retireUnknown' : 'retireHelp')}>
    <div className="space-y-3">
      {failure && <ErrorBanner message={failure} />}
      <Button variant="outline" className="text-destructive" disabled={busy || !settled} onClick={() => void run(async () => {
        if (!(await confirm({ title: t('retireTitle', { name: t('versioned', { id: row.token, version: row.version }) }), description: t('retireConfirm'), confirmLabel: t('retire') }))) return;
        await retireOutcomeIntent(row.token, row.version);
        onDone();
      })}>{t('retire')}</Button>
    </div>
  </SectionPanel>;
}
