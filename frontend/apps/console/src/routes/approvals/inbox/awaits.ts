// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { AgentProposalRow } from '@/lib/api/agent-proposals';

/** When a proposal can no longer be approved: its own expiry, or its command's delivery cutoff if sooner. */
export function proposalDeadline(proposal: AgentProposalRow): string {
  const cutoff = 'commandCutoff' in proposal ? proposal.commandCutoff : null;
  return cutoff && Date.parse(cutoff) < Date.parse(proposal.expiresAt) ? cutoff : proposal.expiresAt;
}

/** Whether a proposal still waits for this person: open, and neither theirs to leave to another nor already approved by them. */
export function awaitsApproval(proposal: AgentProposalRow, username: string | undefined, now: number): boolean {
  return proposal.state === 'PROPOSED' && Date.parse(proposalDeadline(proposal)) > now &&
    (proposal.proposerPrincipal !== username || proposal.impact === 'NORMAL') &&
    !proposal.approvals.some(approval => approval.principal === username);
}
