// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import type { SolutionDiagnostic } from '@/lib/api/solution-setup';
import '@/i18n/lazy/solutionSetup';

const KNOWN_CODES = new Set([
  'REQUIRED', 'INVALID_KEY', 'DUPLICATE', 'TOO_MANY', 'TOO_LONG', 'NOT_PLAIN_TEXT', 'UNKNOWN_VALUE', 'UNKNOWN_METRIC',
  'WRONG_COMPARISON', 'OUT_OF_RANGE', 'RULE_REJECTED', 'BUSY', 'UNSTATED_LIMIT',
]);
const FIELD_LABELS: Record<string, string> = {
  token: 'id', name: 'name', description: 'description', dashboard: 'dashboard', metrics: 'readings', alarms: 'alarms',
  key: 'readingKey', unit: 'unit', dataType: 'readingType', metric: 'alarmReading', op: 'condition', threshold: 'limit',
  forSeconds: 'forSeconds', severity: 'severity', text: 'describeLabel',
};

/** What the service refused, in the form's own field names. */
export function Diagnostics({ diagnostics }: { diagnostics: readonly SolutionDiagnostic[] }) {
  const { t } = useTranslation('solutionSetup');
  if (diagnostics.length === 0) return null;
  const place = (path: string) => {
    const [, list, index, field] = /^(?:(metrics|alarms)\[(\d+)\]\.?)?(\w*)$/.exec(path) ?? [];
    return [
      list && t(list === 'metrics' ? 'readingN' : 'alarmN', { n: Number(index) + 1 }),
      field && FIELD_LABELS[field] && t(FIELD_LABELS[field]),
    ].filter(Boolean).join(' · ');
  };
  return (
    <div role="alert" className="rounded-md border border-destructive/50 bg-destructive/10 px-4 py-3 text-sm">
      <p className="font-medium">{t('fixThese')}</p>
      <ul className="mt-1 list-disc ps-5">
        {diagnostics.map(({ path, code }, i) => {
          const where = place(path);
          const what = t(`problem_${KNOWN_CODES.has(code) ? code : 'OTHER'}`);
          return <li key={i}>{where ? `${where}: ${what}` : what}</li>;
        })}
      </ul>
    </div>
  );
}
