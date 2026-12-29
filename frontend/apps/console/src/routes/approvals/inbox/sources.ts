// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { DecodedClaims } from '@devicechain/client';
import { getAgentProposal, listAgentProposals, type AgentProposalRow } from '@/lib/api/agent-proposals';
import { getApprovalStanding } from '@/lib/api/approval-standing';
import { getAutomationApprovalsWaiting, getBulkChangesWaiting, getBulkChangeWaiting } from '@/lib/api/approvals-inbox';
import { COMMANDS_KIND, OTA_KIND } from '@/lib/api/bulk-changes';
import { getIntentApprovalsWaiting } from '@/lib/api/intent-approvals';
import { getOutcomeReviewsWaiting } from '@/lib/api/outcome-intents';
import { getRollout, listRollouts, type UpdateRollout } from '@/lib/api/update-management';
import { bulkAccess } from '@/routes/bulk-changes/access';
import { hasExpired } from '@/lib/hooks/use-expired';
import type { ProposalArea } from '@/lib/proposal-areas';
import { awaitsApproval, mayApproveKind, proposalDeadline } from './awaits';
import { changeId, intentId, type ApprovalKind, type WaitingItem, type WaitingSource } from './model';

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

function bulkChanges(claims: DecodedClaims): Omit<WaitingSource, 'id'> {
  const { otaOperate, commandOperate } = bulkAccess(claims);
  type Row = Awaited<ReturnType<typeof getBulkChangesWaiting>>['results'][number];
  // Only what the review can start: a device list, in time and of a kind this person may operate. A change
  // that an intent (`intent:`) or an agent's proposal (`agp_`) made is started by its own service, never here.
  const waiting = (rows: Row[]) => rows
    .filter(c => c.dispatch === 'READY' && !c.initiator.startsWith('intent:') && !c.token.startsWith('agp_') && !hasExpired(c.expiresAt) && c.targetKind === 'DEVICE_LIST' && (c.kind === 'config.set' || (c.kind === OTA_KIND && otaOperate) || (c.kind === COMMANDS_KIND && commandOperate)))
    .map((c): WaitingItem => ({
      kind: 'bulk-change', id: c.token, subject: c.name, note: c.kind, scope: c.targetCount,
      proposer: { name: c.initiator }, createdAt: c.createdAt ?? undefined, deadline: c.expiresAt ?? undefined,
    }));
  return {
    load: async () => { const page = await getBulkChangesWaiting(PAGE); return { items: waiting(page.results), limited: partial(page) }; },
    find: async id => { const change = await getBulkChangeWaiting(id); return change ? waiting([change])[0] ?? null : null; },
  };
}

const pausedRollouts = (rows: UpdateRollout[]) => rows
  .filter(r => r.state === 'PAUSED' && (r.pauseReason === 'COHORT_READY' || r.pauseReason === 'COHORT_FAILED'))
  .map((r): WaitingItem => ({
    kind: 'rollout-stage', id: r.token, subject: r.name, note: r.pauseReason!, scope: r.cohorts[r.currentCohort + 1]?.progress.total || undefined,
    proposer: { name: r.createdBy ?? '' }, createdAt: r.stateChangedAt ?? undefined,
  }));
const rollouts: Omit<WaitingSource, 'id'> = {
  load: async () => { const page = await listRollouts({ ...PAGE, state: 'PAUSED' }); return { items: pausedRollouts(page.results), limited: partial(page) }; },
  find: async id => { const rollout = await getRollout(id); return rollout ? pausedRollouts([rollout])[0] ?? null : null; },
};

async function intents() {
  const { reviews, limited } = await getIntentApprovalsWaiting();
  return { limited, items: reviews.map(({ token, cohortSize, requiredApprovals, approval }): WaitingItem => ({
    kind: 'intent-review', id: intentId(token, approval.version, approval.digest), subject: token, scope: cohortSize,
    proposer: { name: approval.requestedBy }, createdAt: approval.requestedAt, deadline: approval.reviewBy,
    approvals: { done: approval.reviewers.length, required: requiredApprovals },
  })) };
}

// In a request of its own, so that an older pod that does not know them refuses nothing else. A list the service
// could not read throws: it is never shown as nothing waiting.
async function outcomes() {
  const { reviews, limited } = await getOutcomeReviewsWaiting();
  return { limited, items: reviews.map(({ token, requiredApprovals, approval }): WaitingItem => ({
    kind: 'outcome-review', id: intentId(token, approval.version, approval.digest), subject: token, scope: 1,
    proposer: { name: approval.requestedBy }, createdAt: approval.requestedAt, deadline: approval.reviewBy,
    approvals: { done: approval.reviewers.length, required: requiredApprovals },
  })) };
}

export function buildSources(ids: WaitingSource['id'][], claims: DecodedClaims): WaitingSource[] {
  const read: Record<WaitingSource['id'], () => Omit<WaitingSource, 'id'>> = {
    alarms: () => proposals('device-management', claims),
    commands: () => proposals('command-delivery', claims),
    intentProposals: () => proposals('automation', claims),
    changeReviews: () => ({ load: changeReviews }),
    bulkChanges: () => bulkChanges(claims),
    rollouts: () => rollouts,
    intents: () => ({ load: intents }),
    outcomes: () => ({ load: outcomes }),
  };
  return ids.map(id => ({ id, ...read[id]() }));
}
