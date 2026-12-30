// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A rule already in the profile, read into the same terms as an alarm of a file.
import { goDurationMs } from '@/routes/device-profiles/canvas/roundtrip';

export interface AlarmTerms {
  metric: string;
  op: string;
  threshold: number;
  forSeconds: number;
  severity: string;
}

const OPS = ['gt', 'ge', 'lt', 'le', 'eq'];
const SEVERITIES = ['critical', 'major', 'minor', 'warning'];
const FIELDS = ['type', 'name', 'description', 'id', 'severity', 'when', 'hold', 'actions'];

/** Null for a rule that is more, or something else, than one fixed limit: it cannot be put beside an alarm. */
export function alarmTerms(definition: string): AlarmTerms | null {
  let rule: Record<string, unknown>;
  try {
    rule = JSON.parse(definition) as Record<string, unknown>;
  } catch {
    return null;
  }
  if (rule === null || typeof rule !== 'object') return null;
  const when = (rule.when ?? {}) as Record<string, unknown>;
  const { metric, op, threshold } = when;
  const actions = Array.isArray(rule.actions) ? (rule.actions as { type?: unknown; guard?: unknown }[]) : [];
  const hold = goDurationMs(typeof rule.hold === 'string' ? rule.hold : '');
  if ((rule.type !== 'threshold' && rule.type !== 'duration') || Object.keys(rule).some((k) => !FIELDS.includes(k))
    || Object.keys(when).length !== 3 || typeof metric !== 'string' || typeof op !== 'string' || !OPS.includes(op)
    || typeof threshold !== 'number' || typeof rule.severity !== 'string' || !SEVERITIES.includes(rule.severity)
    || actions.length !== 1 || actions[0]?.type !== 'raiseAlarm' || actions[0].guard || hold === null || hold % 1000 !== 0) return null;
  return { metric, op, threshold, forSeconds: hold / 1000, severity: rule.severity };
}
