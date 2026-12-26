// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/approvalsInbox';
import { lazy, type ComponentType } from 'react';
import { proposalPath, type ProposalArea } from '@/lib/api/agent-proposals';
import type { ApprovalKind } from './model';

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
};
