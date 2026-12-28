// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/approvalsInbox';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { approveIntentReview, getIntentReview, revokeIntentReview } from '@/lib/api/intent-approvals';
import { formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { formatTime } from '@/lib/utils';
import { useReload } from '@/routes/common';
import { useReviewAction } from '@/routes/automation-reviews/PolicyChangeReview';
import { Fact } from '@/routes/command-batches/Fact';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { ErrorState } from '@/components/ui/error-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { LoadingState } from '@/components/ui/loading-state';
import { SectionPanel } from '@/components/ui/section-panel';
import { Digest, ReviewFrame, useReviewChanged } from '../ReviewFrame';
import { StepUpPrompt } from '../shared';
import { UntrustedText } from '../UntrustedText';
import { parseIntentId } from './model';

const pretty = (spec: string) => { try { return JSON.stringify(JSON.parse(spec), null, 2); } catch { return spec; } };

/** An intent review: the evidence the platform pinned, the published document it covers, and the vote. */
export default function IntentReview({ id }: { id: string }) {
  const { t } = useTranslation('approvalsInbox');
  const { claims } = useAuth();
  const confirm = useConfirm();
  const changed = useReviewChanged();
  const [version, reload] = useReload();
  const [message, setMessage] = useState('');
  const ref = parseIntentId(id);
  const { data, current, loading, error, refetch } = useQuery(
    () => ref ? getIntentReview(ref.token, ref.version, ref.digest) : Promise.resolve(null), [id, version], [id]);
  const { run, busy, failure, stepUp } = useReviewAction();
  if (!data?.evidence.approval) return <ReviewFrame title={t('intentReview')}>
    {loading ? <LoadingState description={t('loading')} /> : <ErrorState description={error || t('reviewNotFound')} onRetry={error ? refetch : undefined} />}
  </ReviewFrame>;

  const { intent, evidence, published } = data;
  const approval = evidence.approval!;
  const report = evidence.shadowReport;
  // Vote only on evidence that is settled on screen, for a round still open, beside the document it covers.
  const mayRevoke = hasAuthority(claims, 'intent:write');
  const canAct = !!current && !busy && approval.state === 'REQUESTED' && Date.parse(approval.reviewBy) > Date.now();
  const done = (key: string) => { setMessage(t(key)); reload(); changed(); };
  const approve = () => run(async () => {
    if (!(await confirm({ title: t('approve'), description: t('approveIntentConfirm', { name: intent.name, count: evidence.cohortSize }),
      confirmLabel: t('approve'), destructive: false }))) return;
    await approveIntentReview(intent.token, approval.version, approval.digest, approval.round);
    done('voted');
  });
  const revoke = () => run(async () => {
    if (!(await confirm({ title: t('revoke'), description: t('revokeConfirm'), confirmLabel: t('revoke') }))) return;
    await revokeIntentReview(intent.token, approval.digest);
    done('revoked');
  });

  return <ReviewFrame title={t('intentReview')} action={<>
    <Button disabled={!canAct || !published || approval.reviewers.includes(claims?.username ?? '')} onClick={() => void approve()}>{t('approve')}</Button>
    {mayRevoke && <Button variant="destructive" disabled={!canAct} onClick={() => void revoke()}>{t('revoke')}</Button>}
  </>} notices={<>
    {error && <ErrorState description={error} onRetry={refetch} />}
    {failure && <ErrorBanner message={failure} />}
    {stepUp && <StepUpPrompt path="/approvals" />}
    {message && <p role="status">{message}</p>}
  </>}>
    <SectionPanel title={t('intentEvidence')}>
      <dl className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Fact label={t('intentDevices')}>{formatNumber(evidence.cohortSize)}</Fact>
        <Fact label={t('intentPerWave')}>{formatNumber(evidence.maxDevicesPerWave)}</Fact>
        <Fact label={t('intentWavesPerHour')}>{formatNumber(evidence.maxWavesPerHour)}</Fact>
        <Fact label={t('intentOpenWaves')}>{formatNumber(evidence.maxOpenWaves)}</Fact>
        <Fact label={t('shadowWindow')}>{formatTime(report.from)} – {formatTime(report.to)}</Fact>
        <Fact label={t('shadowPlans')}>{formatNumber(report.plansRecorded)}</Fact>
        <Fact label={t('shadowChanges')}>{formatNumber(report.wouldBeBulkChanges)}</Fact>
        <Fact label={t('shadowDevices')}>{formatNumber(report.wouldBeLines)}</Fact>
        {report.refusals.length > 0 && <Fact label={t('shadowBlocked')}>{report.refusals.map(r => `${r.code} (${formatNumber(r.count)})`).join(', ')}</Fact>}
        <Fact label={t('digest')}><Digest value={evidence.digest} /></Fact>
      </dl>
    </SectionPanel>
    <SectionPanel title={t('intentDocument', { version: evidence.version })}>
      {published ? <pre tabIndex={0} className="max-h-80 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-3 text-xs">{pretty(published.spec)}</pre>
        : <ErrorState description={t('intentDocumentMissing')} />}
    </SectionPanel>
    <SectionPanel title={t('intentPeople')}>
      <p>{t('intentOwner', { name: intent.name, owner: intent.owner })}</p>
      {published && <p>{t('intentPublished', { name: published.publishedBy, when: formatTime(published.createdAt) })}</p>}
      <p>{t('intentRequested', { name: approval.requestedBy, when: formatTime(approval.requestedAt) })}</p>
      <p>{t('approvals', { done: approval.reviewers.length, required: evidence.requiredApprovals })} {approval.reviewers.join(', ')}</p>
      {intent.description && <div className="mt-3"><p className="text-muted-foreground">{t('intentDescription')}</p><UntrustedText value={intent.description} /></div>}
    </SectionPanel>
  </ReviewFrame>;
}
