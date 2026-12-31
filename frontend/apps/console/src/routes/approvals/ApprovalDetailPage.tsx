// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/approvalsInbox';
import { useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { getAgentProposal, proposalPath, type ProposalArea } from '@/lib/api/agent-proposals';
import { useExpired } from '@/lib/hooks/use-expired';
import { useQuery } from '@/lib/hooks/use-query';
import { formatTime } from '@/lib/utils';
import { useReload } from '@/routes/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { SectionPanel } from '@/components/ui/section-panel';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { Digest, FACTS, ReviewFrame, useReviewChanged } from './ReviewFrame';
import { UntrustedText } from './UntrustedText';
import { ASSISTANT_CLIENT, leftToAnother, mayApproveKind } from './inbox/awaits';
import { ApprovalsGate, ProposalResult, StepUpPrompt, useApprovalAccess } from './shared';

import { useProposalDecision } from './useProposalDecision';
import { CommandProposalReview, commandSnapshot } from './CommandProposalReview';
import { useChangeReview } from './ChangeProposalReview';

export default function ApprovalDetailPage({ area: selectedArea }: { area?: ProposalArea }) {
  const { token = '', area: routeArea } = useParams();
  const area = selectedArea ?? (routeArea === 'command-delivery' || routeArea === 'automation' ? routeArea : 'device-management');
  return <ProposalReview area={area} token={token} />;
}
/** One proposal with its decision, on its own page or in the inbox. */
export function ProposalReview({ area, token }: { area: ProposalArea; token: string }) {
  return <ApprovalsGate><Detail key={JSON.stringify([area, token])} area={area} token={token} /></ApprovalsGate>;
}
function Detail({ area, token }: { area: ProposalArea; token: string }) {
  const { t } = useTranslation('approvals');
  const { claims } = useAuth();
  const command = area === 'command-delivery';
  const [version, reread] = useReload();
  const changed = useReviewChanged();
  const reload = () => { reread(); changed(); };
  const { data: proposal, current, loading, error, refetch } = useQuery(() => area === 'device-management' ? getAgentProposal(token) : getAgentProposal(area, token), [area, token, version], [area, token]);
  const snapshot = proposal?.kind === 'COMMAND_SEND' ? commandSnapshot(proposal) : null;
  const access = useApprovalAccess();
  const standing = proposal ? mayApproveKind(access, proposal.kind) : null;
  const change = useChangeReview(proposal, version);
  // Decide only what this person may decide: a command with a verified snapshot and command:write,
  // an alarm only as an approver, a change only as an approver beside its plan. Otherwise the page is
  // read-only, never an offer the server refuses. Rejecting a command needs only command:write.
  const mayDecide = command ? hasAuthority(claims, 'command:write') : standing;
  const decision = mayDecide && (command ? snapshot : !change || change.planShown) ? current : undefined;
  // What the person's own agent proposed may be another's to approve; the server refuses it
  // (SELF_APPROVAL), so the button is disabled here with the reason shown.
  const left = !!proposal && leftToAnother(proposal, claims?.username, access.mayConfirmOwn);
  const assistant = proposal?.proposerClient === ASSISTANT_CLIENT;
  const mayApprove = !standing || !left ? standing : access.mayConfirmOwn === null && !assistant ? null : false;
  const selfApproval = left && !!standing && mayApprove === false;
  const expired = useExpired(proposal?.expiresAt);
  const { act, busy, canAct: ready, stepUp, rejecting, setRejecting, note, setNote, noteTooLong, info, mutationError } = useProposalDecision(area, token, decision, reload, change?.valuesSeen);
  const canAct = ready && (!command || snapshot !== null) && !expired;
  if (!proposal) return <ReviewFrame title={t('detailTitle')}>{loading ? <LoadingState description={t('loading')} /> : <ErrorState description={error!} onRetry={refetch} />}</ReviewFrame>;
  return <ReviewFrame title={t('detailTitle')} titleAdornment={<Badge variant="secondary">{t('preview')}</Badge>}
    description={token} action={<>
      <Button disabled={!canAct || !mayApprove || change?.valuesChanged} disabledReason={selfApproval ? t('selfApprovalNotAllowed') : mayApprove == null ? t('approvalsInbox:approvalUnknown') : null} onClick={() => void act(true)}>{t('approve')}</Button>
      <Button variant="destructive" disabled={!canAct} onClick={() => setRejecting(true)}>{t('reject')}</Button>
    </>} notices={<>
      {error && <ErrorState description={error} onRetry={refetch} />}
      {mutationError && <ErrorBanner message={mutationError} />}
      {stepUp && <StepUpPrompt path={proposalPath(area, token)} />}
      {info && <p role="status">{info}</p>}
      {selfApproval && proposal.state === 'PROPOSED' && <p role="note">{t('selfApprovalNotAllowed')}</p>}
      {mayDecide === false && proposal.state === 'PROPOSED' && <p role="note">{t('approvalsInbox:mayNotDecide')}</p>}
      {mayDecide && standing === false && proposal.state === 'PROPOSED' && <p role="note">{t('approvalsInbox:mayNotApprove')}</p>}
      {expired && proposal.state === 'PROPOSED' && <p role="note">{t('approvalExpired', { seconds: 0 })}</p>}
      {rejecting && <SectionPanel title={t('reject')}><form className="space-y-3" onSubmit={e => { e.preventDefault(); void act(false); }}>
        <p className="text-sm text-muted-foreground">{t('approvalsInbox:rejectEffect')}</p>
        <label htmlFor="reject-note">{t('note')}</label>
        <Input id="reject-note" value={note} onChange={e => setNote(e.target.value)} />
        {noteTooLong && <p role="alert">{t('noteTooLong')}</p>}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" disabled={!canAct || noteTooLong}>{t('submitReject')}</Button>
          <Button variant="outline" disabled={busy} onClick={() => setRejecting(false)}>{t('common:cancel')}</Button>
        </div>
      </form></SectionPanel>}
    </>}>
      {command && proposal.kind === 'COMMAND_SEND' ? <CommandProposalReview proposal={proposal} snapshot={snapshot} /> : change ? change.body : <SectionPanel title={t('action')}><dl className={FACTS}>
        <dt>{t('kind')}</dt><dd>{t(proposal.kind)}</dd>
        <dt>{t('targets')}</dt><dd>{proposal.targetCount}<ul>{proposal.targets.map(target => <li className="font-mono break-all" key={target}>{target}</li>)}</ul></dd>
        <dt>{t('impact')}</dt><dd><Badge variant="outline">{proposal.impact}</Badge></dd>
        <dt>{t('payload')}</dt><dd><pre className="whitespace-pre-wrap break-all">{proposal.payload}</pre></dd>
        <dt>{t('digest')}</dt><dd><Digest value={proposal.digest} /></dd>
        <dt>{t('policyVersion')}</dt><dd>{proposal.policyVersion}</dd>
        <dt>{t('reasons')}</dt><dd><ul>{proposal.reasons.map(reason => <li key={reason}>{reason}</li>)}</ul></dd>
      </dl></SectionPanel>
      }
      <SectionPanel title={t('proposer')}>
        {assistant && <p>{t('approvalsInbox:assistantClient')}</p>}
        <p className={assistant ? 'font-mono text-xs text-muted-foreground' : undefined}>{proposal.proposerClient}</p><p>{t('actingFor', { principal: proposal.proposerPrincipal })}</p>
        {(command || !proposal.clientAttested) && <Badge variant={proposal.clientAttested ? 'secondary' : 'warning'}>{t(proposal.clientAttested ? 'attested' : 'unverified')}</Badge>}
        {command && <p>{t('policyVersion')}: {proposal.policyVersion}</p>}
        {!command && (!assistant || proposal.rationale) && <><h3 className="mt-3 font-medium">{t('agentRationale')}</h3><UntrustedText value={proposal.rationale ?? ''} /></>}
      </SectionPanel>
      <SectionPanel title={t('decision')}><dl className={FACTS}>
        <dt>{t('state')}</dt><dd>{t(proposal.state)}</dd>
        {(proposal.state === 'EXECUTED' || proposal.state === 'REFUSED') && <>
          <dt>{t('result')}</dt><dd><ProposalResult proposal={change ? { ...proposal, resultRef: change.resultRef } : proposal} /></dd>
        </>}
        <dt>{t('created')}</dt><dd>{formatTime(proposal.createdAt)}</dd>
        <dt>{t('expires')}</dt><dd>{formatTime(proposal.expiresAt)}</dd>
        {(proposal.decidedAt || proposal.decidedBy) && <>
          <dt>{t('decided')}</dt><dd>{formatTime(proposal.decidedAt)}</dd>
          <dt>{t('decidedBy')}</dt><dd>{proposal.decidedBy}</dd>
        </>}
        {proposal.note && <><dt>{t('note')}</dt><dd className="whitespace-pre-wrap">{proposal.note}</dd></>}
        <dt>{t('approvals')}</dt><dd>{t('approvalCount', { done: proposal.approvals.length, required: proposal.requiredApprovals })}
          <ul>{proposal.approvals.map(a => <li key={a.principal}>{t('recordedApproval', { principal: a.principal, when: formatTime(a.approvedAt) })}</li>)}</ul>
        </dd>
      </dl></SectionPanel>
  </ReviewFrame>;
}
