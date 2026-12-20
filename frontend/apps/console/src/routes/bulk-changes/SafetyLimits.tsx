// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { FormField } from '@/components/ui/form-field';
import { NumberField } from '@/components/ui/number-field';
import { formatDuration } from '@/lib/format';
import type { BulkChange } from '@/lib/api/bulk-changes';
import type { BulkChangeCreateSafety } from '@/gql/device-management/graphql';

export const limits = ['maxPostsPerSecond', 'failureThreshold', 'ambiguityThreshold', 'settleDeadlineSeconds'] as const;

export function safetyFrom(form: FormData) {
  const safety: BulkChangeCreateSafety = {};
  for (const key of limits) {
    const value = form.get(key);
    if (value) safety[key] = Number(value);
  }
  return safety;
}

export function SafetyLimits({ current }: { current?: BulkChange['safety'] }) {
  const { t } = useTranslation('bulkChanges');
  const defaults = {
    maxPostsPerSecond: current?.effectivePostsPerSecond ?? 10,
    failureThreshold: current?.effectiveFailureThreshold ?? '',
    ambiguityThreshold: current?.effectiveAmbiguityThreshold ?? '',
    settleDeadlineSeconds: 86400,
  };
  const [deadlineValue, setDeadline] = useState(String(defaults.settleDeadlineSeconds));
  return <div className="space-y-3">
    <h3 className="font-semibold">{t('limits')}</h3>
    <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
      {limits.map(key => {
        const deadline = key === 'settleDeadlineSeconds';
        if (current && deadline) return null;
        const plain = deadline ? formatDuration(Number(deadlineValue)) : '';
        return <FormField key={key} label={t(key)} description={plain ? t('deadlineIs', { duration: plain }) : undefined}>
          <NumberField name={key} min={deadline ? 60 : 1}
            max={deadline ? 604800 : key === 'maxPostsPerSecond' ? 50 : 2147483647}
            {...(deadline ? { value: deadlineValue, onValueChange: setDeadline } : { defaultValue: defaults[key] })}
            required={defaults[key] !== ''} placeholder={t('unlimited')} />
        </FormField>;
      })}
    </div>
    <p className="text-sm text-muted-foreground">{t(current ? 'resumeHelp' : 'limitsHelp')}</p>
  </div>;
}
