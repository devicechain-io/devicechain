// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/approvalsInbox';
import { useEffect, useState } from 'react';
import { useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { getAgentProposal, proposalPath, type ProposalArea } from '@/lib/api/agent-proposals';
import { useQuery } from '@/lib/hooks/use-query';
import { formatTime } from '@/lib/utils';
import { useReload } from '@/routes/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { SectionPanel } from '@/components/ui/section-panel';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { Digest, FACTS, ReviewFrame, useReviewChanged } from './ReviewFrame';
import { UntrustedText } from './UntrustedText';
import { leftToAnother } from './inbox/awaits';
import { ApprovalsGate, ProposalResult, StepUpPrompt, useApprovalAccess } from './shared';

import { useProposalDecision } from './useProposalDecision';
import { CommandProposalReview, commandSnapshot } from './CommandProposalReview';

// useExpired turns true once expiresAt has passed, re-checked every second, so Approve and Reject
// are disabled the moment the countdown reaches zero rather than on the next reload.
function useExpired(expiresAt: string | undefined): boolean {
  const [now, setNow] = useState(Date.now);
  useEffect(() => { const timer = setInterval(() => setNow(Date.now()), 1000); return () => clearInterval(timer); }, []);
  return !!expiresAt && Date.parse(expiresAt) <= now;
}

export default function ApprovalDetailPage({ area: selectedArea }: { area?: ProposalArea }) {
  const { token = '', area: routeArea } = useParams();
  const area = selectedArea ?? (routeArea === 'command-delivery' ? 'command-delivery' : 'device-management');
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
  const { data: proposal, current, loading, error } = useQuery(() => command ? getAgentProposal(area, token) : getAgentProposal(token), [area, token, version], [area, token]);
  const snapshot = proposal?.kind === 'COMMAND_SEND' ? commandSnapshot(proposal) : null;
  const { canApprove, canApproveCommands, mayConfirmOwn } = useApprovalAccess();
  // Decide only what this person may decide: a command with a verified snapshot and command:write,
  // an alarm only as an approver. Otherwise the page is read-only, never an offer the server refuses.
  const decision = command ? (snapshot && hasAuthority(claims, 'command:write') ? current : undefined) : (canApprove ? current : undefined);
  const mayDecide = command ? hasAuthority(claims, 'command:write') : canApprove;
  // Rejecting a command needs only command:write; approving it needs an approver role of the policy too.
  const mayApprove = command ? canApproveCommands : canApprove;
  // What the person's own agent proposed may be another's to approve; the server refuses it
  // (SELF_APPROVAL), so the button is disabled here with the reason shown.
  const selfApproval = !!proposal && leftToAnother(proposal, claims?.username, mayConfirmOwn);
  const expired = useExpired(proposal?.expiresAt);
  const { act, busy, canAct: ready, stepUp, rejecting, setRejecting, note, setNote, noteTooLong, info, mutationError } = useProposalDecision(area, token, decision, reload);
  const canAct = ready && (!command || snapshot !== null) && !expired;
  if (!proposal) return <ReviewFrame title={t('detailTitle')}>{loading ? <LoadingState description={t('loading')} /> : <ErrorState description={error!} />}</ReviewFrame>;
  return <ReviewFrame title={t('detailTitle')} titleAdornment={<Badge variant="secondary">{t('preview')}</Badge>}
    description={token} action={<>
      <Button disabled={!canAct || !mayApprove || selfApproval} disabledReason={selfApproval ? t('selfApprovalNotAllowed') : null} onClick={() => void act(true)}>{t('approve')}</Button>
      <Button variant="destructive" disabled={!canAct} onClick={() => setRejecting(true)}>{t('reject')}</Button>
    </>} notices={<>
      {error && <ErrorState description={error} />}
      {mutationError && <ErrorState description={mutationError} />}
      {stepUp && <StepUpPrompt path={proposalPath(area, token)} />}
      {info && <p role="status">{info}</p>}
      {selfApproval && proposal.state === 'PROPOSED' && <p role="note">{t('selfApprovalNotAllowed')}</p>}
      {mayDecide === false && proposal.state === 'PROPOSED' && <p role="note">{t('approvalsInbox:mayNotDecide')}</p>}
      {mayDecide && mayApprove === false && proposal.state === 'PROPOSED' && <p role="note">{t('approvalsInbox:mayNotApprove')}</p>}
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
      {command && proposal.kind === 'COMMAND_SEND' ? <CommandProposalReview proposal={proposal} snapshot={snapshot} /> : <SectionPanel title={t('action')}><dl className={FACTS}>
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
        <p>{proposal.proposerClient}</p><p>{t('actingFor', { principal: proposal.proposerPrincipal })}</p>
        {(command || !proposal.clientAttested) && <Badge variant={proposal.clientAttested ? 'secondary' : 'warning'}>{t(proposal.clientAttested ? 'attested' : 'unverified')}</Badge>}
        {command && <p>{t('policyVersion')}: {proposal.policyVersion}</p>}
        {!command && <><h3 className="mt-3 font-medium">{t('agentRationale')}</h3><UntrustedText value={proposal.rationale ?? ''} /></>}
      </SectionPanel>
      <SectionPanel title={t('decision')}><dl className={FACTS}>
        <dt>{t('state')}</dt><dd>{t(proposal.state)}</dd>
        {(proposal.state === 'EXECUTED' || proposal.state === 'REFUSED') && <>
          <dt>{t('result')}</dt><dd><ProposalResult proposal={proposal} /></dd>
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
