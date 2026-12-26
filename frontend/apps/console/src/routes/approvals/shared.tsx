// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useContext, useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { StepUpDialog } from '@/components/StepUpDialog';
import { useTranslation } from 'react-i18next';
import { hasAuthority, isScoped } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { getAgentApprovalAccess, getAgentPolicy } from '@/lib/api/agent-policy';
import { useQuery } from '@/lib/hooks/use-query';
import { setStepUpReturn } from '@/lib/stepUpReturn';
import { Button } from '@/components/ui/button';
import { PageShell } from '@/components/ui/page-shell';
import { EmptyState } from '@/components/ui/empty-state';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import type { AgentProposal } from '@/lib/api/agent-proposals';
import { readsWithoutStanding } from '@/lib/proposal-areas';

/** The kinds of proposal that change devices or the platform's configuration, as opposed to alarms and commands, with the page of what they produced (null: the Console has none). */
const CHANGE_KINDS: Record<string, string | null> = { BULK_CHANGE: '/bulk-changes/', INTENT_PUBLISH: null };
export const isChangeKind = (kind: string) => kind in CHANGE_KINDS;
export const refusedKey = (kind: string) => kind === 'COMMAND_SEND' ? 'commandRefused' : isChangeKind(kind) ? 'changeRefused' : 'refused';

export function refusalReasonKey(reason: string, kind = '') {
  switch (reason) {
    case 'DEPENDENCY_CHANGED': return kind === 'COMMAND_SEND' ? 'commandDependencyChanged' : isChangeKind(kind) ? 'changeDependencyChanged' : 'dependencyChanged';
    case 'COMMAND_PROPOSALS_DISABLED': return 'commandProposalsDisabled';
    case 'COMMAND_CUTOFF_PASSED': return 'commandCutoffPassed';
    case 'EXECUTION_RATE_EXCEEDED': return 'executionRateExceeded';
    case 'GROUP_RESTRICTION_NOT_SUPPORTED': return 'groupRestrictionNotSupported';
    case 'DESTRUCTIVE_NEEDS_TWO_APPROVERS': return 'destructiveNeedsTwoApprovers';
    case 'TOKEN_IN_USE': return isChangeKind(kind) ? 'changeTokenInUse' : 'tokenInUse';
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
  const page = CHANGE_KINDS[proposal.kind];
  if (proposal.state === 'EXECUTED') return command ? <div><p>{t('commandQueuedResult')}</p>
    {proposal.resultRef && proposal.deviceToken && <Link className="text-primary underline" to={`/devices/${encodeURIComponent(proposal.deviceToken)}?tab=commands#command-${encodeURIComponent(proposal.resultRef)}`}>{t('commandHistory', { token: proposal.resultRef })}</Link>}
  </div> : isChangeKind(proposal.kind) ? <p>{t(`changeExecuted_${proposal.kind}`)}{' '}
    {proposal.resultRef && (page ? <Link className="text-primary underline" to={page + encodeURIComponent(proposal.resultRef)}>{proposal.resultRef}</Link> : <span className="font-mono">{proposal.resultRef}</span>)}
  </p> : <p>{t('executedResult', { action: t(proposal.kind), count: proposal.targetCount })}</p>;
  if (proposal.state !== 'REFUSED') return null;
  return <div><p>{t(refusedKey(proposal.kind))}</p><ul>{proposal.reasons.map(reason => <li key={reason}>
    {t(refusalReasonKey(reason, proposal.kind), { reason })}
  </li>)}</ul></div>;
}

export function StepUpPrompt({ path }: { path: string }) {
  const { t } = useTranslation('approvals');
  const { logout } = useAuth();
  const [open, setOpen] = useState(false);
  const [fallback, setFallback] = useState(false);
  const [verified, setVerified] = useState(false);
  return <div role="status" className="space-y-2 rounded-md border border-warning p-4">
    <p>{t(verified ? 'stepUpSuccess' : 'stepUp')}</p>
    {fallback ? <><p>{t('stepUpUnavailable')}</p><Button onClick={() => { setStepUpReturn(path); void logout(); }}>{t('signInAgain')}</Button></>
      : !verified && <Button onClick={() => setOpen(true)}>{t('verifyCode')}</Button>}
    <StepUpDialog open={open} onOpenChange={setOpen} onSuccess={() => setVerified(true)} onUnavailable={() => setFallback(true)} />
  </div>;
}

/** What the signed-in person may decide, as established by the gate: whether they are an alarm
 * approver (the policy's approver role); command decisions are judged on command:write. */
const ApprovalAccess = createContext<{ canApprove: boolean }>({ canApprove: false });
export const useApprovalAccess = () => useContext(ApprovalAccess);

export function ApprovalsGate({ children }: { children: ReactNode }) {
  const { claims, identityToken } = useAuth();
  const { t } = useTranslation('approvals');
  if (isScoped(claims)) {
    return <PageShell title={t('title')}><EmptyState description={t('notAuthorized')} /></PageShell>;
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
  const { current: access } = useQuery(getAgentApprovalAccess);
  if (!data) return <PageShell title={t('title')}>{loading
    ? <LoadingState description={t('loading')} /> : <ErrorState description={error!} />}</PageShell>;
  if (!current?.instanceEnabled) return <PageShell title={t('title')}>
    {error ? <ErrorState description={error} /> : <EmptyState description={t('notEnabled')} />}
  </PageShell>;
  // An instance administrator reaches the inbox through the policy, as before.
  return <ApprovalAccess.Provider value={{ canApprove: !!access?.canApprove }}>{children}</ApprovalAccess.Provider>;
}

function ApproverGate({ children }: { children: ReactNode }) {
  const { t } = useTranslation('approvals');
  const { claims } = useAuth();
  const { current, loading } = useQuery(getAgentApprovalAccess);
  if (loading) return <PageShell title={t('title')}><LoadingState description={t('loading')} /></PageShell>;
  if (!current?.instanceEnabled || !current.canApprove && !readsWithoutStanding(claims)) return <PageShell title={t('title')}><EmptyState description={t('notAuthorized')} /></PageShell>;
  // A reader of commands or changes who is not an alarm approver is let in to READ; whether they may decide is
  // passed down, so an alarm proposal never offers them Approve/Reject the server would refuse.
  return <ApprovalAccess.Provider value={{ canApprove: current.canApprove }}>{children}</ApprovalAccess.Provider>;
}
