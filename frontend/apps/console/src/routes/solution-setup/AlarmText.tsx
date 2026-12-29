// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// An alarm's condition and its test results in words, for a recipe and for a package file alike.
import { CheckCircle2, XCircle } from 'lucide-react';
import type { TFunction } from 'i18next';
import { useTranslation } from 'react-i18next';
import { formatDuration, formatExactNumber } from '@/lib/format';
import '@/i18n/lazy/solutionSetup';

function valueText(value: number, unit?: string | null): string {
  return unit ? `${formatExactNumber(value)}\u00a0${unit}` : formatExactNumber(value);
}

/** `t` is bound to solutionSetup. An on/off reading is compared with `eq`. */
export function conditionText(t: TFunction<'solutionSetup'>, op: string, threshold: number, unit?: string | null): string {
  return op === 'eq' ? t(threshold === 1 ? 'whenOn' : 'whenOff') : `${t(`when_${op}`)} ${valueText(threshold, unit)}`;
}

export function AlarmChecks({ checks, op, unit }: {
  checks: readonly { expect: string; value: number; seconds: number; passed: boolean }[];
  op: string;
  unit?: string | null;
}) {
  const { t } = useTranslation('solutionSetup');
  return (
    <ul role="list" className="space-y-1">
      {checks.map((c, i) => (
        <li key={i} className="flex items-start gap-2">
          {c.passed
            ? <CheckCircle2 role="img" aria-label={t('passed')} className="mt-0.5 size-4 shrink-0 text-success" />
            : <XCircle role="img" aria-label={t('failed')} className="mt-0.5 size-4 shrink-0 text-destructive" />}
          {t(`check_${c.expect}${c.seconds > 0 ? '_held' : ''}`, {
            value: op === 'eq' ? t(c.value === 1 ? 'valueOn' : 'valueOff') : valueText(c.value, unit),
            duration: formatDuration(c.seconds),
          })}
        </li>
      ))}
    </ul>
  );
}
