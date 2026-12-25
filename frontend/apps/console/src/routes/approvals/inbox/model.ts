// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the approvals inbox lists. Each area keeps its own records and its own checks: a source only reads
// what that area says waits for the caller, and the review it opens decides through that area's operation.

import type { ProposalArea } from '@/lib/proposal-areas';

export type ApprovalKind = 'alarm-proposal' | 'command-proposal' | 'rule-review' | 'protection-change';

export interface WaitingItem {
  kind: ApprovalKind;
  /** Names the item within its kind: the token its review is opened with. */
  id: string;
  /** What is being decided about: a device, a profile, an alarm action. */
  subject: string;
  /** How many alarms or devices it touches, when the area says so. */
  scope?: number;
  impact?: string;
  /** A state or outcome the area gave it, as a key of the inbox catalog. */
  note?: string;
  proposer: { name: string; client?: string; attested?: boolean };
  /** Written by the proposer. Untrusted: draw it with UntrustedText only. */
  reason?: string;
  createdAt?: string;
  /** When it can no longer be approved, or, for a protection change, when it applies by itself. */
  deadline?: string;
  approvals?: { done: number; required: number };
}

export interface WaitingSource {
  /** Stable name of the source, also its key in the inbox catalog when it does not answer. */
  id: 'alarms' | 'commands' | 'changeReviews';
  /**
   * Reads what waits for THIS caller. It must throw when the area does not answer: an empty list means the
   * area said nothing waits.
   */
  load: () => Promise<{ items: WaitingItem[]; limited: boolean }>;
}

export const itemKey = (item: Pick<WaitingItem, 'kind' | 'id'>) => `${item.kind}/${item.id}`;
export const PROPOSAL_AREA_OF: Partial<Record<ApprovalKind, ProposalArea>> = {
  'alarm-proposal': 'device-management', 'command-proposal': 'command-delivery',
};

/** The soonest deadline first; what has none follows, newest first. */
export function byUrgency(a: WaitingItem, b: WaitingItem): number {
  const time = (value: string | undefined, missing: number) => value ? Date.parse(value) : missing;
  const deadlines = [time(a.deadline, Infinity), time(b.deadline, Infinity)];
  if (deadlines[0] !== deadlines[1]) return deadlines[0] < deadlines[1] ? -1 : 1;
  return time(b.createdAt, 0) - time(a.createdAt, 0) || itemKey(a).localeCompare(itemKey(b));
}
