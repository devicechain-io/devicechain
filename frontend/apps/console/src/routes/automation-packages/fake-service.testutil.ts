// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The network, faked under the real client and the real API modules, so a test sees the requests as
// they would leave: which operation, with which values, and with whose credential.
import { setAuthTokenGetter } from '@devicechain/client';
import { vi } from 'vitest';

export interface Sent { op: string; as: string; variables: Record<string, unknown> }
type Handler = (variables: Record<string, any>) => unknown;

export const refused = (code: string) => ({ errors: [{ message: `refused: ${code}`, extensions: { code } }] });
export const unserved = (type: string, field: string) => ({ errors: [{ message: `Cannot query field "${field}" on type "${type}".` }] });

const page = (field: string, results: unknown[]) => ({ [field]: { results, pagination: { pageStart: 1, pageEnd: results.length, totalRecords: results.length } } });
export const metric = (metricKey: string, dataType: string, unit: string | null, more = {}) => ({ id: metricKey, token: metricKey, metricKey, name: null, dataType, unit, calculated: false, ...more });
export const rule = (token: string, definition: object, more = {}) => ({ id: token, token, name: null, definition: JSON.stringify(definition), enabled: true, entityGroupToken: null, ...more });

export const alarm = (alarmKey: string, more = {}) => ({
  alarmKey, metric: 'temperature', op: 'gt', threshold: 8, forSeconds: 600, severity: 'major', boundMetric: null, missing: [], refusals: [], existingRuleTokens: [],
  alreadyPresent: false, checks: [], proposedDefinition: null, reviewedDigest: null, ...more,
});
export const plan = (alarms: object[], more = {}) => ({
  planAutomationPackage: { label: 'Cold rooms', revision: 2, refusal: null, metrics: [{ key: 'temperature', dataType: 'DOUBLE', unit: '°C' }], alarms, ...more },
});
export const ready = (alarmKey: string, more = {}) => alarm(alarmKey, {
  boundMetric: 'temperature', reviewedDigest: `digest-${alarmKey}`, proposedDefinition: '{"type":"duration"}',
  checks: [{ expect: 'RAISES', value: 8.1, seconds: 600, passed: true }], ...more,
});

/** Starts the service with everything available. A handler returns the data, `refused(…)`, or a promise. */
export function fakeService() {
  const sent: Sent[] = [];
  const session = { token: 'ann@acme' };
  const on: Record<string, Handler> = {
    ExportAutomationPackage: () => ({ exportAutomationPackage: { rules: [], fileJson: null, refusal: 'INVALID_FILE' } }),
    PlanAutomationPackage: ({ bindings }) => plan([bindings.profileToken ? ready('too-warm') : alarm('too-warm', { missing: ['PROFILE'] })]),
    ApplyAutomationPackageRule: ({ bindings }) => ({
      applyAutomationPackageRule: { profileToken: bindings.profileToken, ruleToken: bindings.rules[0].ruleToken, replayed: false, drifted: false },
    }),
    DeviceProfiles: () => page('deviceProfiles', [{ id: '1', token: 'cold', name: 'Cold store' }, { id: '2', token: 'dry', name: 'Dry store' }]),
    MetricDefinitions: () => page('metricDefinitions', [metric('temperature', 'DOUBLE', '°C')]),
    DetectionRules: () => page('detectionRules', []),
  };
  setAuthTokenGetter(async () => session.token);
  vi.stubGlobal('fetch', vi.fn(async (_url: string, init: RequestInit) => {
    const { query, variables } = JSON.parse(init.body as string) as { query: string; variables: Record<string, unknown> };
    const op = /(?:query|mutation) (\w+)/.exec(query)![1];
    sent.push({ op, variables, as: (init.headers as Record<string, string>).Authorization.replace('Bearer ', '') });
    const answer = (await on[op](variables)) as object;
    return Response.json('errors' in answer ? answer : { data: answer });
  }));
  return { on, sent, session, of: (op: string) => sent.filter((s) => s.op === op), stop: () => { setAuthTokenGetter(null); vi.unstubAllGlobals(); } };
}
export const metricsPage = (rows: unknown[]) => page('metricDefinitions', rows);
export const rulesPage = (rows: unknown[]) => page('detectionRules', rows);
