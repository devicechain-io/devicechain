// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useTranslation } from 'react-i18next';
import { formatDuration, formatNumber } from '@/lib/format';
import { COMMANDS_KIND, OTA_KIND } from '@/lib/api/bulk-changes';
import { limits as limitKeys } from './SafetyLimits';
import { valueTypeLabel } from './valueTypes';

const otaFields = ['artifactToken', 'digest', 'signerToken', 'maxInFlight'] as const;

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/**
 * The reviewable contract in words, for configuration, OTA and command changes.
 * It reads only what the contract states; a contract of another shape shows nothing here and
 * the JSON beneath it stays the record.
 */
export function ContractSummary({ contract, devices }: { contract: Record<string, unknown>; devices: number }) {
  const { t } = useTranslation('bulkChanges');
  const { intent, safety } = contract;
  const ota = contract.kind === OTA_KIND;
  const commands = contract.kind === COMMANDS_KIND;
  if (!isObject(intent) || (!ota && !commands && (contract.kind !== 'config.set' || typeof intent.key !== 'string'))) return null;
  const type = typeof intent.valueType === 'string' ? intent.valueType : '';
  const value = intent.unset === true ? t('summaryRemove')
    : typeof intent.value === 'string' ? intent.value : null;
  const limits = isObject(safety) ? safety : {};
  return <dl className="grid gap-x-6 gap-y-2 rounded-md bg-muted p-4 text-sm sm:grid-cols-2" aria-label={t('summary')}>
    <Row label={t('summaryDevices')}>{formatNumber(devices)}</Row>
    {ota ? <>
      {otaFields.map(key => (
        <Row key={key} label={t(key)}><code className="break-all">{String(intent[key] || t('unavailable'))}</code></Row>
      ))}
      {intent.canaryFirst === true && <p>{t('canaryFirst')}</p>}
    </> : commands ? <>
      <Row label={t('command')}><code className="break-all">{String(intent.command)}</code></Row>
      <Row label={t('commandPayload')}>
        {intent.payload ? <code className="whitespace-pre-wrap break-all">{String(intent.payload)}</code> : t('commandNoPayload')}
      </Row>
      <p className="font-medium sm:col-span-2">{t('commandsIrreversible')}</p>
    </> : <>
      <Row label={t('setting')}><code className="break-all">{String(intent.key)}</code></Row>
      <Row label={t('summaryNewValue')}>
        {value === null ? t('unavailable') : <span className="break-all">
          {value}{intent.unset !== true && type && <span className="text-muted-foreground"> · {valueTypeLabel(t, type)}</span>}
        </span>}
      </Row>
    </>}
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
