// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { DecodedClaims } from '@devicechain/client';
import { getAgentProposal, listAgentProposals, type AgentProposalRow } from '@/lib/api/agent-proposals';
import { getApprovalStanding } from '@/lib/api/approval-standing';
import { getAutomationApprovalsWaiting } from '@/lib/api/approvals-inbox';
import type { ProposalArea } from '@/lib/proposal-areas';
import { awaitsApproval, mayApproveKind, proposalDeadline } from './awaits';
import { changeId, type ApprovalKind, type WaitingItem, type WaitingSource } from './model';

const PAGE = { pageNumber: 1, pageSize: 100 };
type Page = { results: unknown[]; pagination: { totalRecords?: number | null } };
/** More rows exist than were read, so the page may not show everything. */
const partial = ({ results, pagination }: Page) =>
  pagination.totalRecords == null ? results.length >= PAGE.pageSize : pagination.totalRecords > results.length;

/** The kinds of proposal each area holds. */
const KINDS: Record<ProposalArea, string[]> = { 'device-management': ['ALARM_ACK', 'ALARM_CLEAR', 'BULK_CHANGE'], 'command-delivery': ['COMMAND_SEND'], automation: ['INTENT_PUBLISH'] };
const ITEM: Record<string, ApprovalKind> = { COMMAND_SEND: 'command-proposal', BULK_CHANGE: 'change-proposal', INTENT_PUBLISH: 'intent-proposal' };

function proposalItem(p: AgentProposalRow): WaitingItem {
  return {
    kind: ITEM[p.kind] ?? 'alarm-proposal', id: p.token,
    subject: 'deviceToken' in p ? `${p.command} · ${p.deviceToken}` : p.targets.join(', '),
    note: p.kind, scope: p.targetCount, impact: p.impact,
    proposer: { name: p.proposerPrincipal, client: p.proposerClient, attested: p.clientAttested },
    reason: 'rationale' in p ? p.rationale || undefined : undefined,
    createdAt: p.createdAt, deadline: proposalDeadline(p),
    approvals: { done: p.approvals.length, required: p.requiredApprovals },
  };
}

function proposals(area: ProposalArea, claims: DecodedClaims): Omit<WaitingSource, 'id'> {
  /** What waits for this person among `read`, once the policy says they approve in this area. */
  const waiting = async (read: () => Promise<AgentProposalRow[]>) => {
    const standing = await getApprovalStanding();
    if (!standing.instanceEnabled || !KINDS[area].some(kind => mayApproveKind(standing, kind))) return [];
    return (await read()).filter(p => mayApproveKind(standing, p.kind) && awaitsApproval(p, claims.username, Date.now(), standing.mayConfirmOwn)).map(proposalItem);
  };
  return {
    load: async () => {
      let limited = false;
      const items = await waiting(async () => {
        const page = await listAgentProposals(area, { ...PAGE, state: 'PROPOSED' });
        limited = partial(page);
        return page.results;
      });
      return { items, limited };
    },
    find: async id => (await waiting(async () => [await getAgentProposal(area, id)]))[0] ?? null,
  };
}

async function changeReviews() {
  const { reviews, policyChanges, limited } = await getAutomationApprovalsWaiting();
  return {
    limited,
    items: [
      ...reviews.map((r): WaitingItem => ({
        kind: 'rule-review', id: r.token, note: r.outcome,
        subject: r.ruleToken ? `${r.profileToken} · ${r.ruleToken}` : r.profileToken,
        proposer: { name: r.createdBy }, createdAt: r.createdAt,
        approvals: { done: r.approvals, required: r.requiredApprovals },
      })),
      ...policyChanges.map((c): WaitingItem => ({
        kind: 'protection-change', id: changeId(c.profileToken, c.token), subject: c.profileToken,
        proposer: { name: c.proposedBy }, createdAt: c.proposedAt, deadline: c.effectiveAt ?? undefined,
      })),
    ],
  };
}

export function buildSources(ids: WaitingSource['id'][], claims: DecodedClaims): WaitingSource[] {
  const read: Record<WaitingSource['id'], () => Omit<WaitingSource, 'id'>> = {
    alarms: () => proposals('device-management', claims),
    commands: () => proposals('command-delivery', claims),
    intentProposals: () => proposals('automation', claims),
    changeReviews: () => ({ load: changeReviews }),
  };
  return ids.map(id => ({ id, ...read[id]() }));
}
