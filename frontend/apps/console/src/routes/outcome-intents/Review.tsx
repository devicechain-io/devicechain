// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useAuth } from '@/auth/AuthProvider';
import { serverErrorCode } from '@/i18n/signInError';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { Detail } from '@/components/ui/detail-list';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { Notice } from '@/components/ui/notice';
import { SectionPanel } from '@/components/ui/section-panel';
import { revokeIntentReview } from '@/lib/api/intent-approvals';
import { listOutcomeIntents, type OutcomePublication } from '@/lib/api/outcome-intents';
import type { OutcomeRun } from '@/lib/api/outcome-runs';
import { formatDateTime } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { Digest } from '@/routes/approvals/ReviewFrame';
import { outcomeAccess } from './access';
import { outcomeError, useOutcomeAction } from './action';
import { Facts, TrialFacts } from './parts';
import { isOpen, rawDigest, reviewState } from './state';

/**
 * The latest review of a version with its frozen trial, and before it every withdrawal the device service has not
 * confirmed. A newer review can take the place of a withdrawn one at any time, so each withdrawal keeps the digest
 * of its own review.
 */
export function Review({ row, runs, onDone }: { row: OutcomePublication; runs: OutcomeRun[]; onDone: () => void }) {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  const mayWithdraw = outcomeAccess(claims).retire;
  // Withdrawals sent from here whose answer did not come, by digest, with what is known instead.
  const [unanswered, setUnanswered] = useState<Record<string, string>>({});
  const { approval, reviewedEvidence } = row;
  const state = approval && reviewState(approval);
  const live = state === 'open' || state === 'approved';
  // An offer or a run whose review is not the live one may belong to a withdrawn review.
  const held = mayWithdraw ? [...new Set(runs.filter(run => run.state === 'OFFERED' || isOpen(run)).map(run => `outcome:${rawDigest(run.reviewDigest)}`))]
    .filter(digest => !(live && digest === approval!.digest)).sort() : [];
  const heldKey = held.join();
  const reviews = useQuery(async () => (await Promise.all(held.map(async digest =>
    (await listOutcomeIntents({ token: row.token, version: row.version, reviewDigest: digest, first: 1 })).rows[0]?.approval)))
    .flatMap(found => found && reviewState(found) === 'withdrawn' ? [found.digest] : []), [heldKey], [heldKey]);
  const pending = [...new Set([...Object.keys(unanswered), ...reviews.data ?? []])];
  const settle = (digest: string, reason?: string) => {
    setUnanswered(({ [digest]: _, ...rest }) => reason ? { ...rest, [digest]: reason } : rest);
    onDone();
  };
  return <>
    {reviews.error && <ErrorState description={t('staleRead', { reason: reviews.error })} onRetry={reviews.refetch} />}
    {pending.map(digest => <Notice key={digest}>
      <p>{unanswered[digest] ?? t('withdrawalOpen')}</p>
      <p>{t('reviewDigest')}: <Digest value={digest} /></p>
      <Withdraw token={row.token} digest={digest} label={t('withdrawAgain')} onDone={settle} />
    </Notice>)}
    {approval && state && reviewedEvidence && <SectionPanel title={t('review')} description={t('reviewHelp')} action={<Badge variant={state === 'approved' ? 'success' : 'secondary'}>{t(`review_${state}`)}</Badge>}>
      <div className="space-y-4">
        <Facts>
          <Detail label={t('askedBy')}>{t('byAt', { name: approval.requestedBy, when: formatDateTime(approval.requestedAt) })}</Detail>
          <Detail label={t('approvedBy')}>{approval.reviewers.join(', ') || t('nobody')}</Detail>
          {state === 'open' && <Detail label={t('reviewBy')}>{formatDateTime(approval.reviewBy)}</Detail>}
          {approval.expiresAt && <Detail label={t('approvalEnds')}>{formatDateTime(approval.expiresAt)}</Detail>}
          {approval.revokedAt && <Detail label={t('withdrawnAt')}>{formatDateTime(approval.revokedAt)}</Detail>}
          <Detail label={t('reviewDigest')}><Digest value={approval.digest} /></Detail>
        </Facts>
        <TrialFacts trial={reviewedEvidence} spec={row.spec} />
        {live && mayWithdraw && !pending.includes(approval.digest) && <Withdraw key={approval.digest} token={row.token} digest={approval.digest} label={t('withdraw')} onDone={settle} />}
      </div>
    </SectionPanel>}
  </>;
}

/** Withdraws the one review named by `digest`, whatever the page shows by the time of the click. */
function Withdraw({ token, digest, label, onDone }: { token: string; digest: string; label: string; onDone: (digest: string, reason?: string) => void }) {
  const { t } = useTranslation('outcomeIntents');
  const confirm = useConfirm();
  const { run, busy, failure } = useOutcomeAction();
  return <div className="space-y-3">
    {failure && <ErrorBanner message={failure} />}
    <Button variant="outline" className="text-destructive" disabled={busy} onClick={() => void run(async () => {
      if (!(await confirm({ title: t('withdrawTitle'), description: t('withdrawConfirm'), confirmLabel: label }))) return;
      try { await revokeIntentReview(token, digest); } catch (err) {
        const code = serverErrorCode(err);
        // Refused by a rule: nothing was withdrawn. Without an answer it may have been, on one side or on both.
        if (code && code !== 'WITHDRAWAL_UNCONFIRMED') throw err;
        return onDone(digest, code ? t('withdrawalOpen') : t('withdrawFailed', { reason: outcomeError(t, err) }));
      }
      onDone(digest);
    })}>{label}</Button>
  </div>;
}
