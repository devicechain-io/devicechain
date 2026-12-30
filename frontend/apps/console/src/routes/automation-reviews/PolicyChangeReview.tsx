// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/automationReview';
import { useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { GraphQLRequestError, hasAuthority, isScoped } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { approveAutomationReviewPolicyChange, cancelAutomationReviewPolicyChange, getAutomationReviewPolicy,
  type AutomationReviewPolicy } from '@/lib/api/automation-reviews';
import { useQuery } from '@/lib/hooks/use-query';
import { serverErrorCode } from '@/i18n/signInError';
import { formatTime } from '@/lib/utils';
import { errMessage, useReload } from '@/routes/common';
import { ReviewFrame, useReviewChanged } from '@/routes/approvals/ReviewFrame';
import { StepUpPrompt } from '@/routes/approvals/shared';
import { Button } from '@/components/ui/button';
import { ErrorState } from '@/components/ui/error-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { LoadingState } from '@/components/ui/loading-state';
import { reviewErrorKey } from './shared';

export type Settings = AutomationReviewPolicy['effective'];
export const protectionPath = (profileToken: string) => `/device-profiles/${encodeURIComponent(profileToken)}?tab=change-review`;
export const policyNotice = (t: TFunction, policy: AutomationReviewPolicy) => policy.pendingChange?.effectiveAt
  ? t('policyDelayed', { time: formatTime(policy.pendingChange.effectiveAt) }) : t('policyWaiting');

/** A refusal that a fresh second factor of the person's own answers. An area with one code for several refusals marks this one. */
export const asksStepUp = (err: unknown) => ['STEP_UP_REQUIRED', 'SECOND_FACTOR_REQUIRED'].includes(serverErrorCode(err) ?? '') ||
  err instanceof GraphQLRequestError && err.errors?.[0]?.extensions?.stepUpRequired === true;

/** One decision at a time, with its refusal in words and the second factor asked for when needed. */
export function useReviewAction() {
  const { t } = useTranslation('automationReview');
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  const [failure, setFailure] = useState('');
  const [stepUp, setStepUp] = useState(false);
  const run = async (send: () => Promise<void>) => {
    if (inFlight.current) return;
    inFlight.current = true; setBusy(true); setFailure(''); setStepUp(false);
    try { await send(); } catch (err) {
      if (asksStepUp(err)) setStepUp(true);
      else { const key = reviewErrorKey(serverErrorCode(err)); setFailure(key ? t(key) : errMessage(err)); }
    } finally { inFlight.current = false; setBusy(false); }
  };
  return { run, busy, failure, stepUp };
}

/** The pending change to a profile's protection: what would apply, who proposed it, and the decision. */
export function PolicyChangeReview({ policy, onDone }: { policy: AutomationReviewPolicy; onDone: (message: string) => void }) {
  const { t } = useTranslation('automationReview');
  const { claims } = useAuth();
  const { run, busy, failure, stepUp } = useReviewAction();
  const pending = policy.pendingChange;
  if (pending?.state !== 'PENDING') return null;
  const write = hasAuthority(claims, 'device:write') && !isScoped(claims);
  const decide = (approve: boolean) => run(async () => {
    if (!(await (approve ? approveAutomationReviewPolicyChange : cancelAutomationReviewPolicyChange)(pending.token))) throw new Error(t('noResult'));
    onDone(t(approve ? 'policyApplied' : 'policyCancelled'));
  });
  return <div className="space-y-2">
    <h3 className="font-medium">{t('pendingProtection')}</h3>{pending.proposed && <SettingsSummary settings={pending.proposed} />}
    <p>{pending.proposedBy} · {formatTime(pending.proposedAt)}</p><p>{policyNotice(t, policy)}</p>
    {failure && <ErrorBanner message={failure} />}
    {stepUp && <StepUpPrompt path={protectionPath(policy.profileToken)} />}
    {write && pending.proposedBy !== claims?.username && <p className="text-sm text-muted-foreground">{t('policyEffect')}</p>}
    {write && <div className="flex flex-wrap gap-2">
      {pending.proposedBy !== claims?.username && <Button disabled={busy} onClick={() => void decide(true)}>{t('approve')}</Button>}
      <Button variant="outline" disabled={busy} onClick={() => void decide(false)}>{t('cancelPolicyChange')}</Button>
    </div>}
  </div>;
}

/** The change named by `token`, opened from the approvals inbox, with the settings it would replace. One that took its place is not decided here. */
export function ProtectionChangeReview({ profileToken, token }: { profileToken: string; token: string }) {
  const { t } = useTranslation('automationReview');
  const [version, reload] = useReload();
  const changed = useReviewChanged();
  const [message, setMessage] = useState('');
  const { current: policy, loading, error, refetch } = useQuery(() => getAutomationReviewPolicy(profileToken), [profileToken, version]);
  return <ReviewFrame title={t('protection')}>
    {message && <p role="status">{message}</p>}
    {loading ? <LoadingState description={t('loading')} /> : !policy ? <ErrorState description={error || t('notFound')} onRetry={error ? refetch : undefined} /> : <>
      <Link className="text-primary underline" to={protectionPath(profileToken)}>{profileToken}</Link>
      <div className="space-y-2"><h3 className="font-medium">{t('currentProtection')}</h3>
        <SettingsSummary settings={policy.effective} /></div>
      {policy.pendingChange?.token === token ? <PolicyChangeReview policy={policy} onDone={text => { setMessage(text); reload(); changed(); }} />
        : !message && <p role="status">{t('POLICY_CHANGE_NOT_PENDING')}</p>}
    </>}
  </ReviewFrame>;
}

export function SettingsSummary({ settings: s }: { settings: Settings }) {
  const { t } = useTranslation('automationReview');
  return <p>{t(s.required ? 'protected' : 'notProtected')} · {t('approvalsSetting', { count: s.requiredApprovals })} · {t(s.allowSelfApproval ? 'selfApprovalAllowed' : 'selfApprovalDisallowed')} · {t('lifetimeSetting', { hours: s.approvalTtlSeconds / 3600 })} · {t('factorSetting', { minutes: s.stepUpMaxAgeSeconds / 60 })}</p>;
}
