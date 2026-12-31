// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Averages over a time window (Preview) in the formula editor: a small form that writes
// `window.avg(temp, "15m")`, and the notice about a formula that has one. The server still judges
// the formula; the form only spares the author its spelling and states the limits before they bite.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { HintText } from '@/components/ui/hint-text';
import { Notice } from '@/components/ui/notice';
import { NumberField } from '@/components/ui/number-field';
import { Select, SelectItem } from '@/components/ui/select';
import { useQuery } from '@/lib/hooks/use-query';
import { listMetricDefinitions, liveAveragesEnabled } from '@/lib/api/device-management';
import { liveAverageUsage } from '@/lib/api/event-processing';
import { formatNumber } from '@/lib/format';
import '@/i18n/lazy/deviceProfiles';

/** The most readings one window holds; above it the metric has no average. */
export const WINDOW_READINGS_MAX = 1024;

/** The most different windows (metric and length) in one profile. */
const PROFILE_WINDOWS_MAX = 8;

const UNITS = { m: { seconds: 60, max: 1440 }, h: { seconds: 3600, max: 24 } };
type Unit = keyof typeof UNITS;

/** An average already in the formula: a formula may have only one, so the form replaces it. */
const EXISTING = /\bwindow\.avg\((?:[^()"']|"[^"]*"|'[^']*')*\)/;

/** The call as the formula language spells it: a key that is no plain name is read as m["key"]. */
export function averageCall(key: string, length: string): string {
  const metric = /^[A-Za-z_][A-Za-z0-9_]*$/.test(key) ? key : `m[${JSON.stringify(key)}]`;
  return `window.avg(${metric}, "${length}")`;
}

/** The formula with the call in place of the average it had, or else of the given selection. */
export function withAverage(expression: string, call: string, from: number, to: number): string {
  if (EXISTING.test(expression)) return expression.replace(EXISTING, () => call);
  return expression.slice(0, from) + call + expression.slice(to);
}

export function AverageForm({ profileToken, onInsert }: { profileToken: string; onInsert: (call: string) => void }) {
  const { t } = useTranslation('deviceProfiles');
  const [open, setOpen] = useState(false);
  if (!open) {
    return (
      <Button type="button" size="sm" variant="outline" onClick={() => setOpen(true)}>
        {t('averageOpen')}
      </Button>
    );
  }
  return (
    <AverageFields
      profileToken={profileToken}
      onCancel={() => setOpen(false)}
      onInsert={(call) => {
        onInsert(call);
        setOpen(false);
      }}
    />
  );
}

function AverageFields({
  profileToken,
  onInsert,
  onCancel,
}: {
  profileToken: string;
  onInsert: (call: string) => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation(['deviceProfiles', 'common']);
  const defs = useQuery(() => listMetricDefinitions(profileToken), [profileToken]);
  const [metric, setMetric] = useState('');
  const [length, setLength] = useState('15');
  const [unit, setUnit] = useState<Unit>('m');

  // window.avg reads one measured number: no calculated metric, text or yes/no value.
  const keys = (defs.current ?? [])
    .filter((d) => !d.calculated && (d.dataType === 'DOUBLE' || d.dataType === 'INTEGER'))
    .map((d) => d.metricKey);
  const count = /^[1-9][0-9]*$/.test(length) ? Number(length) : 0;
  const valid = count > 0 && count <= UNITS[unit].max;

  return (
    <div className="space-y-3 rounded-md border p-3" data-testid="average-form">
      <p className="text-sm font-medium">{t('averageTitle')}</p>
      <FormRow cols={3}>
        <FormField label={t('averageMetric')} htmlFor="avg-metric">
          <Combobox
            id="avg-metric"
            value={metric}
            onChange={setMetric}
            options={keys.map((value) => ({ value }))}
            allowClear={false}
            emptyMessage={t('averageNoMetrics')}
          />
        </FormField>
        <FormField label={t('averageLength')} htmlFor="avg-length">
          <NumberField
            id="avg-length"
            value={length}
            onValueChange={setLength}
            emptyOnInvalid
            inputMode="numeric"
            min={1}
            max={UNITS[unit].max}
            step={1}
          />
        </FormField>
        <FormField label={t('averageUnit')} htmlFor="avg-unit">
          <Select id="avg-unit" value={unit} onChange={(v) => setUnit(v as Unit)}>
            <SelectItem value="m">{t('averageMinutes')}</SelectItem>
            <SelectItem value="h">{t('averageHours')}</SelectItem>
          </Select>
        </FormField>
      </FormRow>
      {defs.error && (
        <p role="alert" className="text-sm text-destructive">
          {defs.error}
        </p>
      )}
      {valid ? (
        <HintText size="md">
          {t('averageLimit', {
            max: formatNumber(WINDOW_READINGS_MAX),
            seconds: formatNumber(Math.ceil((count * UNITS[unit].seconds) / WINDOW_READINGS_MAX)),
          })}
        </HintText>
      ) : (
        <HintText size="md">{t('averageRange')}</HintText>
      )}
      <HintText size="md">{t('averageCounts', { max: PROFILE_WINDOWS_MAX })}</HintText>
      <div className="flex gap-2">
        <Button
          type="button"
          size="sm"
          disabled={!valid || !metric}
          onClick={() => onInsert(averageCall(metric, `${count}${unit}`))}
        >
          {t('averageInsert')}
        </Button>
        <Button type="button" size="sm" variant="outline" onClick={onCancel}>
          {t('common:cancel')}
        </Button>
      </div>
    </div>
  );
}

/** What the author of an average has to know: whether it can be published, and how much is used. */
export function AverageNotice() {
  const { t } = useTranslation('deviceProfiles');
  const enabled = useQuery(liveAveragesEnabled, []).current;
  return (
    <Notice title={t('averageNoticeTitle')} data-testid="formula-history-only">
      <p>{t('averageNoticeSample')}</p>
      {/* Neither is said while the answer is unknown: each would be a claim about this instance. */}
      {enabled === true && <p>{t('averageNoticeOn')}</p>}
      {enabled === false && <p>{t('averageNoticeOff')}</p>}
      {enabled === true && <AverageUsage />}
    </Notice>
  );
}

function AverageUsage() {
  const { t } = useTranslation('deviceProfiles');
  const usage = useQuery(liveAverageUsage, []).current;
  if (!usage) return null;
  const refused = usage.overLimit + usage.noRoom;
  return (
    <div data-testid="average-usage">
      <p>
        {t('averageUsage', {
          readings: formatNumber(usage.readings),
          windows: formatNumber(usage.windows),
          readingsAllowed: formatNumber(usage.readingsAllowed),
          windowsAllowed: formatNumber(usage.windowsAllowed),
        })}
      </p>
      {refused > 0 && <p className="text-warning">{t('averageUsageRefused', { count: refused, shown: formatNumber(refused) })}</p>}
    </div>
  );
}
