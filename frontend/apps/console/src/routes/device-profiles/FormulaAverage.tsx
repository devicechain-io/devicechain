// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Averages over a time window (Preview) in the formula editor: a small form that writes
// `window.avg(temp, "15m")`, and the notice about a formula that has one. The server still judges
// the formula; the form only spares the author its spelling and states the limits before they bite.

import { useState, type ReactNode } from 'react';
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
import { distanceExpression } from './unusual-reading';
import '@/i18n/lazy/deviceProfiles';

/** The most readings one window holds; above it the metric has no average. */
export const WINDOW_READINGS_MAX = 1024;

/** The most different windows (metric and length) in one profile. */
const PROFILE_WINDOWS_MAX = 8;

const UNITS = { m: { seconds: 60, max: 1440 }, h: { seconds: 3600, max: 24 } };
type Unit = keyof typeof UNITS;

/** A window length as typed: the number and its unit. */
export interface WindowLength {
  count: string;
  unit: Unit;
}
export const DEFAULT_WINDOW: WindowLength = { count: '15', unit: 'm' };

/** The metrics window.avg can read: measured numbers, no calculated metric, text or yes/no value. */
export function measuredNumbers<T extends { calculated: boolean; dataType: string }>(defs: readonly T[]): T[] {
  return defs.filter((d) => !d.calculated && (d.dataType === 'DOUBLE' || d.dataType === 'INTEGER'));
}

/** The length as the formula language spells it (`15m`), or null while it is out of range. */
export function windowText({ count, unit }: WindowLength): string | null {
  const n = /^[1-9][0-9]*$/.test(count) ? Number(count) : 0;
  return n > 0 && n <= UNITS[unit].max ? `${n}${unit}` : null;
}

/**
 * The length and unit of a window, in one row after the metric they belong to, with what that length
 * allows a device to report.
 */
export function WindowLengthFields({
  value,
  onChange,
  leading,
}: {
  value: WindowLength;
  onChange: (v: WindowLength) => void;
  leading: ReactNode;
}) {
  const { t } = useTranslation('deviceProfiles');
  const { count, unit } = value;
  return (
    <>
      <FormRow cols={3}>
        {leading}
        <FormField label={t('averageLength')} htmlFor="avg-length">
          <NumberField
            id="avg-length"
            value={count}
            onValueChange={(next) => onChange({ count: next, unit })}
            emptyOnInvalid
            inputMode="numeric"
            min={1}
            max={UNITS[unit].max}
            step={1}
          />
        </FormField>
        <FormField label={t('averageUnit')} htmlFor="avg-unit">
          <Select id="avg-unit" value={unit} onChange={(v) => onChange({ count, unit: v as Unit })}>
            <SelectItem value="m">{t('averageMinutes')}</SelectItem>
            <SelectItem value="h">{t('averageHours')}</SelectItem>
          </Select>
        </FormField>
      </FormRow>
      {windowText(value) ? (
        <HintText size="md">
          {t('averageLimit', {
            max: formatNumber(WINDOW_READINGS_MAX),
            seconds: formatNumber(Math.ceil((Number(count) * UNITS[unit].seconds) / WINDOW_READINGS_MAX)),
          })}
        </HintText>
      ) : (
        <HintText size="md">{t('averageRange')}</HintText>
      )}
    </>
  );
}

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

export function AverageForm({
  profileToken,
  onInsert,
  distance = false,
}: {
  profileToken: string;
  onInsert: (call: string) => void;
  // The whole formula "distance from average" (see unusual-reading.ts) rather than the average call.
  distance?: boolean;
}) {
  const { t } = useTranslation('deviceProfiles');
  const [open, setOpen] = useState(false);
  if (!open) {
    return (
      <Button type="button" size="sm" variant="outline" onClick={() => setOpen(true)}>
        {t(distance ? 'unusualFormulaOpen' : 'averageOpen')}
      </Button>
    );
  }
  return (
    <AverageFields
      profileToken={profileToken}
      distance={distance}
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
  distance,
}: {
  profileToken: string;
  distance: boolean;
  onInsert: (call: string) => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation(['deviceProfiles', 'common']);
  const defs = useQuery(() => listMetricDefinitions(profileToken), [profileToken]);
  const [metric, setMetric] = useState('');
  const [span, setSpan] = useState(DEFAULT_WINDOW);

  const measured = measuredNumbers(defs.current ?? []);
  const length = windowText(span);

  return (
    <div className="space-y-3 rounded-md border p-3" data-testid="average-form">
      <p className="text-sm font-medium">{t(distance ? 'unusualFormulaTitle' : 'averageTitle')}</p>
      {distance && <HintText size="md">{t('unusualFormulaHelp')}</HintText>}
      <WindowLengthFields
        value={span}
        onChange={setSpan}
        leading={
          <FormField label={t('averageMetric')} htmlFor="avg-metric">
            <Combobox
              id="avg-metric"
              value={metric}
              onChange={setMetric}
              options={measured.map((d) => ({ value: d.metricKey }))}
              allowClear={false}
              emptyMessage={t('averageNoMetrics')}
            />
          </FormField>
        }
      />
      {defs.error && (
        <p role="alert" className="text-sm text-destructive">
          {defs.error}
        </p>
      )}
      <HintText size="md">{t('averageCounts', { max: PROFILE_WINDOWS_MAX })}</HintText>
      <div className="flex gap-2">
        <Button
          type="button"
          size="sm"
          disabled={!length || !metric}
          onClick={() => {
            const picked = measured.find((d) => d.metricKey === metric);
            if (!length || !picked) return;
            onInsert(distance ? distanceExpression(metric, picked.dataType, length) : averageCall(metric, length));
          }}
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

/**
 * "Distance from average" beside "Average over time", for a formula that is still empty. Offered only
 * where live averages are known to be on: off and not yet known both offer nothing.
 */
export function DistanceForm({ profileToken, onInsert }: { profileToken: string; onInsert: (formula: string) => void }) {
  const enabled = useQuery(liveAveragesEnabled, []).current;
  if (enabled !== true) return null;
  return <AverageForm distance profileToken={profileToken} onInsert={onInsert} />;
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
