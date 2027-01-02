// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ApprovalStanding } from '@/lib/api/approval-standing';
import type { AgentProposalRow } from '@/lib/api/agent-proposals';

/** When a proposal can no longer be approved: its own expiry, or its command's delivery cutoff if sooner. */
export function proposalDeadline(proposal: AgentProposalRow): string {
  const cutoff = 'commandCutoff' in proposal ? proposal.commandCutoff : null;
  return cutoff && Date.parse(cutoff) < Date.parse(proposal.expiresAt) ? cutoff : proposal.expiresAt;
}

/** The client the Console assistant proposes through (core/auth ConsoleAssistantClientID). */
export const ASSISTANT_CLIENT = 'devicechain-console-assistant';

type Proposal = Pick<AgentProposalRow, 'proposerPrincipal' | 'proposerClient' | 'impact' | 'requiredApprovals'>;
/** Whether this person's own agent proposed it and it is not known to be theirs to approve. What they proposed through the assistant never is. */
export const leftToAnother = (proposal: Proposal, username: string | undefined, mayConfirmOwn: boolean | null = true) =>
  proposal.proposerPrincipal === username && (!mayConfirmOwn || proposal.proposerClient === ASSISTANT_CLIENT || proposal.impact !== 'NORMAL' || proposal.requiredApprovals > 1);

/** Whether a proposal still waits for this person: open, and neither theirs to leave to another nor already approved by them. */
export function awaitsApproval(proposal: AgentProposalRow, username: string | undefined, now: number, mayConfirmOwn?: boolean | null): boolean {
  return proposal.state === 'PROPOSED' && Date.parse(proposalDeadline(proposal)) > now &&
    !leftToAnother(proposal, username, mayConfirmOwn) &&
    !proposal.approvals.some(approval => approval.principal === username);
}

/** Whether the policy lets this person approve proposals of `kind`. Null while it is not known: an older server answers only for alarms. */
export const mayApproveKind = ({ canApprove, canApproveKinds }: Partial<ApprovalStanding>, kind: string): boolean | null =>
  canApproveKinds?.some(own => own === kind) ?? (kind.startsWith('ALARM_') ? canApprove : null) ?? null;
