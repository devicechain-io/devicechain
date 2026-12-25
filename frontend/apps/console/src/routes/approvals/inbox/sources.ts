// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { DecodedClaims } from '@devicechain/client';
import { listAgentProposals, type AgentProposalRow } from '@/lib/api/agent-proposals';
import { getAgentApprovalAccess } from '@/lib/api/agent-policy';
import { getAutomationApprovalsWaiting } from '@/lib/api/approvals-inbox';
import type { ProposalArea } from '@/lib/proposal-areas';
import { awaitsApproval, proposalDeadline } from './awaits';
import type { WaitingItem, WaitingSource } from './model';

const PAGE = { pageNumber: 1, pageSize: 100 };
type Page = { results: unknown[]; pagination: { totalRecords?: number | null } };
/** More rows exist than were read, so the page may not show everything. */
const partial = ({ results, pagination }: Page) =>
  pagination.totalRecords == null ? results.length >= PAGE.pageSize : pagination.totalRecords > results.length;
const NOTHING = { items: [], limited: false };

function proposalItem(kind: 'alarm-proposal' | 'command-proposal', p: AgentProposalRow): WaitingItem {
  return {
    kind, id: p.token,
    subject: 'deviceToken' in p ? `${p.command} · ${p.deviceToken}` : p.targets.join(', '),
    note: p.kind, scope: p.targetCount, impact: p.impact,
    proposer: { name: p.proposerPrincipal, client: p.proposerClient, attested: p.clientAttested },
    reason: 'rationale' in p ? p.rationale || undefined : undefined,
    createdAt: p.createdAt, deadline: proposalDeadline(p),
    approvals: { done: p.approvals.length, required: p.requiredApprovals },
  };
}

async function proposals(area: ProposalArea, claims: DecodedClaims) {
  const access = await getAgentApprovalAccess();
  if (!access.instanceEnabled || (area === 'device-management' && !access.canApprove)) return NOTHING;
  const page = await listAgentProposals(area, { ...PAGE, state: 'PROPOSED' });
  return {
    items: page.results.filter(p => awaitsApproval(p, claims.username, Date.now()))
      .map(p => proposalItem(area === 'command-delivery' ? 'command-proposal' : 'alarm-proposal', p)),
    limited: partial(page),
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
        // Reviewed by profile: a profile has one pending change, and its settings are read with the profile's.
        kind: 'protection-change', id: c.profileToken, subject: c.profileToken,
        proposer: { name: c.proposedBy }, createdAt: c.proposedAt, deadline: c.effectiveAt ?? undefined,
      })),
    ],
  };
}

export function buildSources(ids: WaitingSource['id'][], claims: DecodedClaims): WaitingSource[] {
  const load: Record<WaitingSource['id'], WaitingSource['load']> = {
    alarms: () => proposals('device-management', claims),
    commands: () => proposals('command-delivery', claims),
    changeReviews,
  };
  return ids.map(id => ({ id, load: load[id] }));
}
