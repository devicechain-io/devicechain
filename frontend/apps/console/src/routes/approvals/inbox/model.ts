// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the approvals inbox lists. Each area keeps its own records and its own checks: a source only reads
// what that area says waits for the caller, and the review it opens decides through that area's operation.

export type ApprovalKind = 'alarm-proposal' | 'change-proposal' | 'command-proposal' | 'intent-proposal' | 'rule-review' | 'protection-change' | 'bulk-change' | 'rollout-stage' | 'intent-review' | 'outcome-review';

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
  id: 'alarms' | 'commands' | 'intentProposals' | 'changeReviews' | 'bulkChanges' | 'rollouts' | 'intents' | 'outcomes';
  /**
   * Reads what waits for THIS caller. It must throw when the area does not answer: an empty list means the
   * area said nothing waits.
   */
  load: () => Promise<{ items: WaitingItem[]; limited: boolean }>;
  /** One item read by its id: null when it does not wait for this caller. For a source whose list may be cut short. */
  find?: (id: string) => Promise<WaitingItem | null>;
}

export const SOURCE_OF: Record<ApprovalKind, WaitingSource['id']> = {
  'alarm-proposal': 'alarms', 'change-proposal': 'alarms', 'command-proposal': 'commands', 'intent-proposal': 'intentProposals', 'rule-review': 'changeReviews', 'protection-change': 'changeReviews',
  'bulk-change': 'bulkChanges', 'rollout-stage': 'rollouts', 'intent-review': 'intents', 'outcome-review': 'outcomes',
};

export const itemKey = (item: Pick<WaitingItem, 'kind' | 'id'>) => `${item.kind}/${item.id}`;

// An intent review is found by the version and evidence digest it is about, not by the intent alone.
export const intentId = (token: string, version: number, digest: string) => JSON.stringify([token, version, digest]);
export function parseIntentId(id: string): { token: string; version: number; digest: string } | null {
  try {
    const [token, version, digest] = JSON.parse(id) as unknown[];
    return typeof token === 'string' && typeof version === 'number' && typeof digest === 'string' ? { token, version, digest } : null;
  } catch { return null; }
}

// A protection change is named by its own token as well as its profile's: another may replace it, and a
// decision is only ever about the one that was listed.
export const changeId = (profileToken: string, token: string) => JSON.stringify([profileToken, token]);
export function parseChangeId(id: string): { profileToken: string; token: string } | null {
  try {
    const [profileToken, token] = JSON.parse(id) as unknown[];
    return typeof profileToken === 'string' && typeof token === 'string' ? { profileToken, token } : null;
  } catch { return null; }
}

/** The soonest deadline first; what has none follows, newest first. */
export function byUrgency(a: WaitingItem, b: WaitingItem): number {
  const time = (value: string | undefined, missing: number) => value ? Date.parse(value) : missing;
  const deadlines = [time(a.deadline, Infinity), time(b.deadline, Infinity)];
  if (deadlines[0] !== deadlines[1]) return deadlines[0] < deadlines[1] ? -1 : 1;
  return time(b.createdAt, 0) - time(a.createdAt, 0) || itemKey(a).localeCompare(itemKey(b));
}
