// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/approvalsInbox';
import { lazy, type ComponentType } from 'react';
import { proposalPath, type ProposalArea } from '@/lib/api/agent-proposals';
import { parseChangeId, parseIntentId, type ApprovalKind } from './model';

interface Review {
  /** The review and its decision, drawn in the inbox: the same component as on the item's own page. */
  Component: ComponentType<{ id: string }>;
  /** The item's own page, when it has one. */
  path?: (id: string) => string;
}

const proposal = (area: ProposalArea): Review => ({
  Component: lazy(async () => {
    const { ProposalReview } = await import('../ApprovalDetailPage');
    return { default: ({ id }: { id: string }) => <ProposalReview area={area} token={id} /> };
  }),
  path: id => proposalPath(area, id),
});

export const REVIEWS: Record<ApprovalKind, Review> = {
  'alarm-proposal': proposal('device-management'),
  'change-proposal': proposal('device-management'),
  'command-proposal': proposal('command-delivery'),
  'intent-proposal': proposal('automation'),
  'rule-review': {
    Component: lazy(async () => {
      const { RuleReview } = await import('@/routes/automation-reviews/AutomationReviewPage');
      return { default: ({ id }: { id: string }) => <RuleReview token={id} /> };
    }),
    path: id => `/automation-reviews/${encodeURIComponent(id)}`,
  },
  'protection-change': {
    Component: lazy(async () => {
      const { ProtectionChangeReview } = await import('@/routes/automation-reviews/PolicyChangeReview');
      return { default: ({ id }: { id: string }) => <ProtectionChangeReview {...(parseChangeId(id) ?? { profileToken: id, token: '' })} /> };
    }),
    path: id => `/device-profiles/${encodeURIComponent(parseChangeId(id)?.profileToken ?? id)}?tab=change-review`,
  },
  'bulk-change': {
    Component: lazy(async () => {
      const { BulkChangeReview } = await import('@/routes/bulk-changes/BulkChangeDetailPage');
      return { default: ({ id }: { id: string }) => <BulkChangeReview token={id} /> };
    }),
    path: id => `/bulk-changes/${encodeURIComponent(id)}`,
  },
  'rollout-stage': {
    Component: lazy(async () => {
      const { RolloutReview } = await import('@/routes/updates/RolloutDetailPage');
      return { default: ({ id }: { id: string }) => <RolloutReview token={id} /> };
    }),
    path: id => `/updates/rollouts/${encodeURIComponent(id)}`,
  },
  'intent-review': { Component: lazy(() => import('./IntentReview')) },
  'outcome-review': {
    Component: lazy(() => import('./OutcomeReview')),
    path: id => { const ref = parseIntentId(id); return ref ? `/outcome-intents/${encodeURIComponent(ref.token)}?version=${ref.version}` : '/outcome-intents'; },
  },
};
