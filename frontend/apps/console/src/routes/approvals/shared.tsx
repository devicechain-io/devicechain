// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useContext, useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { StepUpDialog } from '@/components/StepUpDialog';
import { useTranslation } from 'react-i18next';
import { hasAuthority, isScoped } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { getAgentPolicy } from '@/lib/api/agent-policy';
import { getApprovalStanding, type ApprovalStanding } from '@/lib/api/approval-standing';
import { useQuery } from '@/lib/hooks/use-query';
import { setStepUpReturn } from '@/lib/stepUpReturn';
import { ReviewFrame, useInboxRound, useReturnPath } from './ReviewFrame';
import { Button } from '@/components/ui/button';
import { EmptyState } from '@/components/ui/empty-state';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import type { AgentProposal } from '@/lib/api/agent-proposals';

export function refusalReasonKey(reason: string, command = false) {
  switch (reason) {
    case 'DEPENDENCY_CHANGED': return command ? 'commandDependencyChanged' : 'dependencyChanged';
    case 'COMMAND_PROPOSALS_DISABLED': return 'commandProposalsDisabled';
    case 'COMMAND_CUTOFF_PASSED': return 'commandCutoffPassed';
    case 'EXECUTION_RATE_EXCEEDED': return 'executionRateExceeded';
    case 'GROUP_RESTRICTION_NOT_SUPPORTED': return 'groupRestrictionNotSupported';
    case 'DESTRUCTIVE_NEEDS_TWO_APPROVERS': return 'destructiveNeedsTwoApprovers';
    case 'TOKEN_IN_USE': return 'tokenInUse';
    case 'ALREADY_ADMITTED': return 'alreadyAdmitted';
    case 'VALIDATION_UNAVAILABLE': return 'validationUnavailable';
    case 'INSTANCE_ACTUATION_OFF':
    case 'TENANT_ACTUATION_OFF': return 'actionsOffReason';
    case 'OPERATOR_SUSPENDED': return 'suspendedReason';
    case 'KIND_REFUSED_BY_POLICY':
    case 'NO_PUBLISHED_POLICY': return 'policyRefusalReason';
    default: return 'refusalReason';
  }
}

export function ProposalResult({ proposal }: { proposal: Pick<AgentProposal, 'state' | 'kind' | 'targetCount' | 'reasons'> & { deviceToken?: string; resultRef?: string | null } }) {
  const { t } = useTranslation('approvals');
  const command = proposal.kind === 'COMMAND_SEND';
  if (proposal.state === 'EXECUTED') return command ? <div><p>{t('commandQueuedResult')}</p>
    {proposal.resultRef && proposal.deviceToken && <Link className="text-primary underline" to={`/devices/${encodeURIComponent(proposal.deviceToken)}?tab=commands#command-${encodeURIComponent(proposal.resultRef)}`}>{t('commandHistory', { token: proposal.resultRef })}</Link>}
  </div> : <p>{t('executedResult', { action: t(proposal.kind), count: proposal.targetCount })}</p>;
  if (proposal.state !== 'REFUSED') return null;
  return <div><p>{t(command ? 'commandRefused' : 'refused')}</p><ul>{proposal.reasons.map(reason => <li key={reason}>
    {t(refusalReasonKey(reason, command), { reason })}
  </li>)}</ul></div>;
}

/** `path` is the review's own page; opened in the inbox, a sign-in returns to the inbox instead. */
export function StepUpPrompt({ path }: { path: string }) {
  const returnTo = useReturnPath(path);
  const { t } = useTranslation('approvals');
  const { logout } = useAuth();
  const [open, setOpen] = useState(false);
  const [fallback, setFallback] = useState(false);
  const [verified, setVerified] = useState(false);
  return <div role="status" className="space-y-2 rounded-md border border-warning p-4">
    <p>{t(verified ? 'stepUpSuccess' : 'stepUp')}</p>
    {fallback ? <><p>{t('stepUpUnavailable')}</p><Button onClick={() => { setStepUpReturn(returnTo); void logout(); }}>{t('signInAgain')}</Button></>
      : !verified && <Button onClick={() => setOpen(true)}>{t('verifyCode')}</Button>}
    <StepUpDialog open={open} onOpenChange={setOpen} onSuccess={() => setVerified(true)} onUnavailable={() => setFallback(true)} />
  </div>;
}

/** What the signed-in person may approve, as the published policy says and the gate read it; empty until then. */
const ApprovalAccess = createContext<Partial<ApprovalStanding>>({ canApprove: false, canApproveCommands: false });
export const useApprovalAccess = () => useContext(ApprovalAccess);
const useStanding = () => useQuery(getApprovalStanding, [useInboxRound()]);

export function ApprovalsGate({ children }: { children: ReactNode }) {
  const { claims, identityToken } = useAuth();
  const { t } = useTranslation('approvals');
  if (isScoped(claims)) {
    return <ReviewFrame title={t('title')}><EmptyState description={t('notAuthorized')} /></ReviewFrame>;
  }
  // Drop policy, proposals and local decision state when another tab changes the session.
  const sessionKey = JSON.stringify([claims?.tenant, claims?.username, identityToken]);
  return hasAuthority(claims, 'agent:admin')
    ? <InstanceGate key={sessionKey}>{children}</InstanceGate>
    : <ApproverGate key={sessionKey}>{children}</ApproverGate>;
}
function InstanceGate({ children }: { children: ReactNode }) {
  const { t } = useTranslation('approvals');
  const { data, current, loading, error } = useQuery(getAgentPolicy);
  // Administering the policy is not approving: an administrator decides alarm proposals only
  // with real approver standing, read the same way as for everyone else.
  const { current: access } = useStanding();
  if (!data) return <ReviewFrame title={t('title')}>{loading
    ? <LoadingState description={t('loading')} /> : <ErrorState description={error!} />}</ReviewFrame>;
  if (!current?.instanceEnabled) return <ReviewFrame title={t('title')}>
    {error ? <ErrorState description={error} /> : <EmptyState description={t('notEnabled')} />}
  </ReviewFrame>;
  // An instance administrator reaches the inbox through the policy, as before.
  return <ApprovalAccess.Provider value={access ?? {}}>{children}</ApprovalAccess.Provider>;
}

function ApproverGate({ children }: { children: ReactNode }) {
  const { t } = useTranslation('approvals');
  const { claims } = useAuth();
  // `data` keeps the review, and a note being typed in it, on the page while the standing is read again.
  const { data, current, loading } = useStanding();
  if (loading && !data) return <ReviewFrame title={t('title')}><LoadingState description={t('loading')} /></ReviewFrame>;
  if (!data?.instanceEnabled || !data.canApprove && !hasAuthority(claims, 'command:read')) return <ReviewFrame title={t('title')}><EmptyState description={t('notAuthorized')} /></ReviewFrame>;
  // A command reader who is not an approver is let in to READ; whether they may decide is
  // passed down, so an alarm proposal never offers them Approve/Reject the server would refuse.
  return <ApprovalAccess.Provider value={current ?? {}}>{children}</ApprovalAccess.Provider>;
}
