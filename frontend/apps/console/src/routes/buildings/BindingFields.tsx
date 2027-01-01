// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Which device and which of its metrics a piece of equipment shows, and what the numbers mean. Nothing is
// chosen for the person: a device without a chosen metric stays so, and the plan says that one is missing.
import { useTranslation } from 'react-i18next';
import { Plus, X } from 'lucide-react';
import { formatUnit } from '@devicechain/dashboards';
import { SEVERITY_LEVELS, type SeverityLevel } from '@devicechain/widget-sdk/thresholds';
import { ASYNC_COMBOBOX_PAGE_SIZE, AsyncCombobox } from '@/components/ui/async-combobox';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { IconButton } from '@/components/ui/icon-button';
import { Notice } from '@/components/ui/notice';
import { NumberField } from '@/components/ui/number-field';
import { Select, SelectItem } from '@/components/ui/select';
import { getDeviceMetricVocabulary, getDeviceRows, listDevices } from '@/lib/api/device-management';
import { getLatestMeasurements } from '@/lib/api/device-state';
import { optionOf } from '@/lib/api/pickers';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/buildings';
import { MAX_LIMITS, NEW_LIMIT, STALE, isMetric, linkedTo, unlinked, type Binding, type Kind } from './equipment';
import { readingText } from './plan-device';
import { Field } from './PointFields';

const ANY_STEP = 'any';
/** METRIC_TEXT_TYPE of lib/vocab, which would bring the forms of the profile pages along. */
const TEXT = 'STRING';
const SCALE = ['min', 'max'] as const;

interface Metric {
  key: string;
  unit?: string | null;
  /** Its last value, when there is one and it may be read. */
  last?: string;
}

/** What can drive a symbol: every numeric metric its profile declares, and those it sent without declaring them. */
async function metricsOf(device: string): Promise<Metric[]> {
  const [declared, sent] = await Promise.all([getDeviceMetricVocabulary(device), getLatestMeasurements(device).then(({ readings }) => readings, () => [])]);
  const text = new Set(declared?.filter(({ dataType }) => dataType === TEXT).map(({ metricKey }) => metricKey));
  const units = new Map(declared?.map(({ metricKey, unit }) => [metricKey, unit]));
  const last = new Map(sent.filter(({ value }) => value !== null).map((reading) => [reading.name, readingText({ ...reading, unit: units.get(reading.name) ?? undefined })]));
  return [...new Set([...units.keys(), ...last.keys()])].filter((key) => !text.has(key) && isMetric(key)).sort().map((key) => ({ key, unit: units.get(key), last: last.get(key) }));
}

/** The number and the ID of a device as one choice, so that no later answer can part them. Neither has spaces. */
const choiceOf = ({ id, token }: NonNullable<Binding['device']>) => `${id} ${token}`;
const offered = (row: Parameters<typeof optionOf>[0] & { id: string }) => ({ ...optionOf(row), value: choiceOf(row) });

/** `refused`: the server did not find the device any more, whatever was read here before. */
export function BindingFields({ kind, binding, refused, onChange }: { kind: Kind | 'pipe'; binding: Binding; refused: boolean; onChange: (binding: Binding) => void }) {
  const { t } = useTranslation('buildings');
  const { device, metricKey, thresholds } = binding;
  const token = device?.token;
  const { current: found, error: unread } = useQuery(() => (token ? getDeviceRows([token]) : Promise.resolve([])), [token]);
  const metrics = useQuery(() => (token ? metricsOf(token) : Promise.resolve([])), [token]);
  const gone = !!device && (refused || (!!found && !found.some(({ id }) => id === device.id)));
  const change = (next: Partial<Binding>) => onChange({ ...binding, ...next });
  const unlink = () => onChange(unlinked(kind, binding));
  const known = metrics.current ?? [];
  const unlisted = metricKey !== '' && !known.some(({ key }) => key === metricKey);
  const options = [...(unlisted ? [{ value: metricKey }] : []), ...known.map(({ key, unit, last }) => ({ value: key, description: last ? t('metricLast', { value: last }) : formatUnit(unit) || undefined }))];

  return (
    <div className="space-y-4 border-t border-border pt-4">
      <FormField label={t('device')} description={device ? undefined : t('deviceHelp')}>
        <AsyncCombobox
          value={device && !gone && (found || unread) ? choiceOf(device) : ''}
          placeholder={gone ? undefined : token}
          search={async (nameContains) => {
            const { results, pagination } = await listDevices({ pageNumber: 1, pageSize: ASYNC_COMBOBOX_PAGE_SIZE, nameContains });
            return { options: results.map(offered), total: pagination.totalRecords ?? undefined };
          }}
          resolve={async (value) => { const row = found?.find((one) => choiceOf(one) === value); return row ? offered(row) : { value, label: token }; }}
          onChange={(value) => { const [id, chosen] = value.split(' '); if (chosen) onChange(linkedTo(binding, { id, token: chosen })); else unlink(); }}
        />
      </FormField>
      {gone && <Notice role="status" action={<Button size="sm" variant="outline" onClick={unlink}>{t('areaUnlink')}</Button>}>{t('deviceGone', { token })}</Notice>}
      {device && !gone && (
        <>
          <FormField label={t('metric')} description={unlisted && metrics.current ? t('metricUnlisted') : undefined}>
            <Combobox options={options} value={metricKey} disabled={!metrics.current} allowClear={false} placeholder={t('metricChoose')} emptyMessage={t('metricNone')} onChange={(key) => change({ metricKey: key })} />
          </FormField>
          {metrics.error && <Notice role="alert" action={<Button size="sm" variant="outline" onClick={metrics.refetch}>{t('common:retry')}</Button>}>{t('metricsFailed')}</Notice>}
          {kind === 'tank' ? (
            <div className="grid grid-cols-2 items-end gap-2">
              {SCALE.map((end) => <Field key={end} id={`binding-${end}`} label={t(`scale_${end}`)} value={binding[end] ?? NaN} onChange={(value) => change({ [end]: Number.isNaN(value) ? undefined : value })} />)}
            </div>
          ) : <Field id="binding-on" label={t(kind === 'pipe' ? 'flowsFrom' : 'onAt')} description={t(kind === 'pipe' ? 'onAtHelpPipe' : 'onAtHelp')} value={binding.onAt ?? 1} onChange={(onAt) => change({ onAt })} />}
          <div role="group" aria-label={t('limits')} className="space-y-2">
            <p aria-hidden className="font-medium">{t('limits')}</p>
            {thresholds.map((limit, i) => {
              const set = (next: Partial<typeof limit>) => change({ thresholds: thresholds.map((one, at) => (at === i ? { ...one, ...next } : one)) });
              return (
                <div key={i} className="grid grid-cols-[minmax(0,1fr)_minmax(0,1.3fr)_auto] items-center gap-2">
                  <NumberField aria-label={t('limitFrom', { number: i + 1 })} value={Number.isNaN(limit.value) ? '' : String(limit.value)} step={ANY_STEP} emptyOnInvalid onValueChange={(text) => set({ value: text === '' ? NaN : Number(text) })} />
                  <Select ariaLabel={t('limitLevel', { number: i + 1 })} value={limit.level} onChange={(level) => set({ level: level as SeverityLevel })}>
                    {SEVERITY_LEVELS.map((level) => <SelectItem key={level} value={level}>{t(`level_${level}`)}</SelectItem>)}
                  </Select>
                  <IconButton size="md" label={t('limitRemove', { number: i + 1 })} onClick={() => change({ thresholds: thresholds.filter((_, at) => at !== i) })}><X size={16} /></IconButton>
                </div>
              );
            })}
            <Button size="sm" variant="outline" disabled={thresholds.length >= MAX_LIMITS} onClick={() => change({ thresholds: [...thresholds, NEW_LIMIT] })}><Plus />{t('limitAdd')}</Button>
            <p className="text-xs text-muted-foreground">{t('limitsHelp')}</p>
          </div>
          <Field id="binding-stale" label={t('staleAfter')} description={t('staleAfterHelp')} value={binding.staleAfterSeconds} min={STALE[0]} max={STALE[1]} onChange={(staleAfterSeconds) => change({ staleAfterSeconds })} />
        </>
      )}
    </div>
  );
}
