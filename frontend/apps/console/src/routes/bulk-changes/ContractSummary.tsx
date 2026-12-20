// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useTranslation } from 'react-i18next';
import { formatDuration, formatNumber } from '@/lib/format';
import { valueTypeLabel } from './valueTypes';

const limitKeys = ['maxPostsPerSecond', 'failureThreshold', 'ambiguityThreshold', 'settleDeadlineSeconds'] as const;

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/**
 * The sealed contract in words: how many devices, which setting, the new value and the limits.
 * It reads only what the contract states; a contract of another shape shows nothing here and
 * the JSON beneath it stays the record.
 */
export function ContractSummary({ contract, devices }: { contract: Record<string, unknown>; devices: number }) {
  const { t } = useTranslation('bulkChanges');
  const { intent, safety } = contract;
  if (contract.kind !== 'config.set' || !isObject(intent) || typeof intent.key !== 'string') return null;
  const type = typeof intent.valueType === 'string' ? intent.valueType : '';
  const value = intent.unset === true ? t('summaryRemove')
    : typeof intent.value === 'string' ? intent.value : null;
  const limits = isObject(safety) ? safety : {};
  return <dl className="grid gap-x-6 gap-y-2 rounded-md bg-muted p-4 text-sm sm:grid-cols-2" aria-label={t('summary')}>
    <Row label={t('summaryDevices')}>{formatNumber(devices)}</Row>
    <Row label={t('setting')}><code className="break-all">{intent.key}</code></Row>
    <Row label={t('summaryNewValue')}>
      {value === null ? t('unavailable') : <span className="break-all">
        {value}{intent.unset !== true && type && <span className="text-muted-foreground"> · {valueTypeLabel(t, type)}</span>}
      </span>}
    </Row>
    <div className="sm:col-span-2">
      <dt className="text-muted-foreground">{t('limits')}</dt>
      <dd className="mt-1 grid gap-x-6 gap-y-1 sm:grid-cols-2">
        {limitKeys.map(key => {
          const raw = limits[key];
          const seconds = key === 'settleDeadlineSeconds' && typeof raw === 'number' ? formatDuration(raw) : '';
          return <span key={key} className="flex justify-between gap-2">
            <span className="text-muted-foreground">{t(key)}</span>
            <span className="tabular-nums">{typeof raw === 'number'
              ? <>{formatNumber(raw)}{seconds && <span className="text-muted-foreground"> ({seconds})</span>}</>
              : t('unlimited')}</span>
          </span>;
        })}
      </dd>
    </div>
  </dl>;
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return <div className="min-w-0"><dt className="text-muted-foreground">{label}</dt><dd>{children}</dd></div>;
}
