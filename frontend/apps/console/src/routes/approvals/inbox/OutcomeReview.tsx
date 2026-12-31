// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/approvalsInbox';
import '@/i18n/lazy/outcomeIntents';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useAuth } from '@/auth/AuthProvider';
import { approveIntentReview } from '@/lib/api/intent-approvals';
import { declineOutcomeReview, listOutcomeIntents } from '@/lib/api/outcome-intents';
import { formatDateTime } from '@/lib/format';
import { useExpired } from '@/lib/hooks/use-expired';
import { useQuery } from '@/lib/hooks/use-query';
import { useReload } from '@/routes/common';
import { useOutcomeAction } from '@/routes/outcome-intents/action';
import { Facts, RuleSummary, SafetyWarning, TrialFacts } from '@/routes/outcome-intents/parts';
import { reviewState } from '@/routes/outcome-intents/state';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { Detail } from '@/components/ui/detail-list';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { SectionPanel } from '@/components/ui/section-panel';
import { Digest, ReviewFrame, useReviewChanged } from '../ReviewFrame';
import { StepUpPrompt } from '../shared';
import { mayVoteOnIntents } from './eligibility';
import { parseIntentId } from './model';

/** A review of an outcome intent: what it may do, the trial frozen when the review was asked for, and the vote. */
export default function OutcomeReview({ id }: { id: string }) {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  const confirm = useConfirm();
  const changed = useReviewChanged();
  const [version, reload] = useReload();
  const [message, setMessage] = useState('');
  const ref = parseIntentId(id);
  const { data, current, loading, error, refetch } = useQuery(async () => ref
    ? (await listOutcomeIntents({ token: ref.token, version: ref.version, reviewDigest: ref.digest })).rows.find(r => r.approval?.digest === ref.digest) ?? null
    : null, [id, version], [id]);
  const late = useExpired(data?.approval?.reviewBy);
  const { run, busy, failure, stepUp } = useOutcomeAction();
  if (!data?.approval || !data.reviewedEvidence) return <ReviewFrame title={t('review')}>
    {loading ? <LoadingState description={t('loading')} /> : <ErrorState description={error || t('reviewNotFound')} onRetry={error ? refetch : undefined} />}
  </ReviewFrame>;

  const { approval, reviewedEvidence: evidence } = data;
  const state = late && approval.state === 'REQUESTED' ? 'expired' : reviewState(approval);
  const me = claims?.username ?? '';
  const involved = [data.publisher, approval.requestedBy, ...approval.reviewers].includes(me);
  const mayVote = mayVoteOnIntents(claims);
  // Only on the answer that is on screen now, for a review still open, by someone who may vote and has no part in it.
  const canAct = !!current && !busy && state === 'open' && mayVote && !involved;
  const vote = (approve: boolean) => run(async () => {
    if (!(await confirm({ title: t(approve ? 'approveTitle' : 'declineTitle'), description: t(approve ? 'approveConfirm' : 'declineConfirm'),
      confirmLabel: t(approve ? 'approve' : 'decline'), destructive: !approve }))) return;
    await (approve ? approveIntentReview : declineOutcomeReview)(data.token, approval.version, approval.digest, approval.round);
    setMessage(t(approve ? 'approvedNow' : 'declinedNow'));
    reload(); changed();
  });

  return <ReviewFrame title={t('review')} action={<>
    <Button disabled={!canAct} onClick={() => void vote(true)}>{t('approve')}</Button>
    <Button variant="outline" disabled={!canAct} onClick={() => void vote(false)}>{t('decline')}</Button>
  </>} notices={<>
    {error && <ErrorState description={t('staleRead', { reason: error })} onRetry={refetch} />}
    {failure && <ErrorBanner message={failure} />}
    {stepUp && <StepUpPrompt path="/approvals" />}
    {message && <p role="status">{message}</p>}
    {!message && state !== 'open' && <p role="status">{t(`review_${state}`)}</p>}
    {!message && state === 'open' && !mayVote && <p>{t('voteNeeds')}</p>}
    {!message && state === 'open' && mayVote && involved && <p>{t('voteInvolved')}</p>}
  </>}>
    <SafetyWarning />
    <SectionPanel title={t('rule')}><RuleSummary spec={data.spec} /></SectionPanel>
    <SectionPanel title={t('frozenTrial')} description={t('reviewHelp')}><TrialFacts trial={evidence} spec={data.spec} /></SectionPanel>
    <SectionPanel title={t('people')}>
      <Facts>
        <Detail label={t('colPublished')}>{t('byAt', { name: data.publisher, when: formatDateTime(data.publishedAt) })}</Detail>
        <Detail label={t('askedBy')}>{t('byAt', { name: approval.requestedBy, when: formatDateTime(approval.requestedAt) })}</Detail>
        <Detail label={t('approvedBy')}>{approval.reviewers.join(', ') || t('nobody')}</Detail>
        <Detail label={t('reviewBy')}>{formatDateTime(approval.reviewBy)}</Detail>
        <Detail label={t('reviewDigest')}><Digest value={approval.digest} /></Detail>
      </Facts>
    </SectionPanel>
  </ReviewFrame>;
}
