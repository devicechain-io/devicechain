// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the browser holds of an import: the file, where it goes, and the one request without an answer.
//
// It lives in memory only, so that a person can follow a link to the change review and come back,
// and it belongs to the session it was made in: after a sign-out, a new sign-in or a tenant switch
// there is nothing to come back to.
import type { RequestOptions } from '@devicechain/client';
import { tenantSessionSignal } from '@/auth/tenantSession';
import type { PackageBindings, PackagePlan, PackageReading } from '@/lib/api/automation-packages';
import type { MetricDefinition } from '@/lib/api/device-management';

/** Everything the person chose. A new object for every edit, so a check counts only for the one it was made with. */
export interface Choices {
  profile: string;
  /** Reading key in the file to local metric key. */
  metrics: Record<string, string>;
  /** Alarm key in the file to the ID of the new rule. */
  rules: Record<string, string>;
}

export interface PendingApply {
  requestId: string;
  alarmKey: string;
  reviewedDigest: string;
}

export interface PackageWork {
  packageJson: string;
  /** The file as the server read it, before anything was chosen. */
  file: PackagePlan;
  choices: Choices;
  /** What was chosen for other profiles, so that looking at one of them loses nothing. */
  others?: Record<string, Choices>;
  /** Sent, and no answer came: the rule may have been added. */
  pending?: PendingApply;
}

export const noChoices: Choices = { profile: '', metrics: {}, rules: {} };

/** The same file for another profile. Measurements and IDs belong to a profile, so each has its own. */
export function forProfile(work: PackageWork, profile: string): PackageWork {
  const { choices, others } = work;
  if (choices.profile === profile) return work;
  return {
    ...work,
    choices: others?.[profile] ?? { profile, metrics: {}, rules: {} },
    others: choices.profile ? { ...others, [choices.profile]: choices } : others,
  };
}

export type Session = Required<Pick<RequestOptions, 'ownsSession'>>;

/** The session this was called in: whether it is still the current one, for requests and for answers. */
export function thisSession(): Session {
  const session = tenantSessionSignal();
  return { ownsSession: () => !session.aborted };
}

let kept: { session: Session; work: PackageWork } | null = null;

/** `session` is the one the work was made in, so a late answer never lands in the next one. */
export function keepWork(session: Session, work: PackageWork | null): void {
  if (session.ownsSession()) kept = work && { session, work };
}

export function keptWork(): PackageWork | null {
  return kept?.session.ownsSession() ? kept.work : null;
}

/** Only a choice that was made is sent; the server answers what is still missing. */
export function bindings(choices: Choices): PackageBindings {
  const chosen = (map: Record<string, string>) => Object.entries(map).filter(([, value]) => value !== '');
  return {
    profileToken: choices.profile || null,
    metrics: chosen(choices.metrics).map(([packageKey, metricKey]) => ({ packageKey, metricKey })),
    rules: chosen(choices.rules).map(([alarmKey, ruleToken]) => ({ alarmKey, ruleToken })),
  };
}

type LocalMetric = Pick<MetricDefinition, 'metricKey' | 'dataType' | 'unit' | 'calculated'>;

/** Mirrors the server's comparison as a hint while choosing; the server decides. */
export function mismatch(wanted: PackageReading, local: LocalMetric): { type: boolean; unit: boolean } {
  return { type: wanted.dataType !== local.dataType, unit: wanted.unit !== (local.unit ?? '') };
}

/**
 * The matches nobody has to think about: the same key, type and unit, measured, and only one of them.
 * Everything else is left open for the person to choose.
 */
export function sureMatches(readings: readonly PackageReading[], metrics: readonly LocalMetric[]): Record<string, string> {
  const sure: Record<string, string> = {};
  for (const reading of readings) {
    const same = metrics.filter((m) => m.metricKey === reading.key);
    if (same.length !== 1 || same[0].calculated) continue;
    const differs = mismatch(reading, same[0]);
    if (!differs.type && !differs.unit) sure[reading.key] = reading.key;
  }
  return sure;
}
