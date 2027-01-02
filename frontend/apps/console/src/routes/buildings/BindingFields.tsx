// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Which device and which of its metrics a piece of equipment shows, and what the numbers mean. Nothing is
// chosen for the person: a device without a chosen metric stays so, and the plan says that one is missing.
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus, X } from 'lucide-react';
import { hasAuthority } from '@devicechain/client';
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
import { useAuth } from '@/auth/AuthProvider';
import { getDeviceMetricVocabulary, getDeviceRows, listDevices } from '@/lib/api/device-management';
import { getLatestMeasurements } from '@/lib/api/device-state';
import { optionOf } from '@/lib/api/pickers';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/buildings';
import { MAX_LIMITS, NEW_LIMIT, STALE, bindingProblem, isMetric, linkedTo, settledBinding, unlinked, type Binding, type Kind } from './equipment';
import type { Reading } from './live';
import { equipmentText, readValue, useBindingReading, type SymbolState } from './live-equipment';
import { BindingArt } from './PlanEquipment';
import { readingText } from './plan-device';
import { Field } from './PointFields';

const ANY_STEP = 'any';
/** METRIC_TEXT_TYPE of lib/vocab, which would bring the forms of the profile pages along. */
const TEXT = 'STRING';
const SCALE = ['min', 'max'] as const;

/** What can drive a symbol: every numeric metric its profile declares, and those it sent without declaring them. */
async function metricsOf(device: string, allowed: boolean) {
  const [declared, sent] = await Promise.all([
    getDeviceMetricVocabulary(device),
    allowed ? getLatestMeasurements(device).then(({ readings }) => readings, () => 'failed' as const) : undefined,
  ]);
  const text = new Set(declared?.filter(({ dataType }) => dataType === TEXT).map(({ metricKey }) => metricKey));
  const units = new Map(declared?.map(({ metricKey, unit }) => [metricKey, unit]));
  const readings = Array.isArray(sent)
    ? sent.map((reading) => ({ ...reading, unit: units.get(reading.name) ?? undefined }))
    : sent;
  const last = new Map<string, string>();
  if (Array.isArray(readings)) {
    for (const reading of readings) {
      if (reading.value !== null) last.set(reading.name, readingText(reading));
    }
  }
  const options = [...new Set([...units.keys(), ...last.keys()])].filter((key) => !text.has(key) && isMetric(key)).sort()
    .map((key) => ({ key, unit: units.get(key), last: last.get(key) }));
  return { options, readings };
}

/** The number and the ID of a device as one choice, so that no later answer can part them. Neither has spaces. */
const choiceOf = ({ id, token }: NonNullable<Binding['device']>) => `${id} ${token}`;
const offered = (row: Parameters<typeof optionOf>[0] & { id: string }) => ({ ...optionOf(row), value: choiceOf(row) });

/** `refused`: the server did not find the device any more, whatever was read here before. */
export function BindingFields({ kind, binding, refused, onChange }: { kind: Kind | 'pipe'; binding: Binding; refused: boolean; onChange: (binding: Binding) => void }) {
  const { t } = useTranslation('buildings');
  const { device, metricKey, thresholds } = binding;
  const { claims } = useAuth();
  const allowed = hasAuthority(claims, 'state:read');
  const token = device?.token;
  const { current: found, error: unread } = useQuery(() => (token ? getDeviceRows([token]) : Promise.resolve([])), [token]);
  const metrics = useQuery(() => (token ? metricsOf(token, allowed) : Promise.resolve(undefined)), [token, device?.id, allowed]);
  const gone = !!device && (refused || (!!found && !found.some(({ id }) => id === device.id)));
  const change = (next: Partial<Binding>) => onChange({ ...binding, ...next });
  const unlink = () => onChange(unlinked(kind, binding));
  const readings = metrics.error ? 'failed' : metrics.current?.readings;
  const known = metrics.current?.options ?? [];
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
          {metricKey && (
            <BindingPreview key={`${device.id} ${metricKey}`} kind={kind} binding={binding} allowed={allowed}
              readings={readings} unit={known.find(({ key }) => key === metricKey)?.unit} />
          )}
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

/** A trial value belongs to this field alone. Only edits to the settings go back to the draft. */
function BindingPreview({ kind, binding, readings, allowed, unit }: {
  kind: Kind | 'pipe';
  binding: Binding;
  readings: Reading[] | 'failed' | undefined;
  allowed: boolean;
  unit?: string | null;
}) {
  const { t } = useTranslation('buildings');
  const [sample, setSample] = useState(NaN);
  const draft = settledBinding(binding);
  const last = useBindingReading(kind, draft, readings, allowed);
  const problem = bindingProblem(kind, draft);
  const trial = !problem && Number.isFinite(sample) ? readValue(kind, draft, sample) : undefined;
  const value = last.reading && last.reading.value !== null ? readingText(last.reading) : undefined;

  return (
    <div className="space-y-3 rounded-md border border-border bg-muted/30 p-3">
      <PreviewState piece={last} label={value ? t('metricLast', { value }) : t('bindingLast')} problem={problem} />
      <div className="space-y-2 border-t border-border pt-3">
        <Field id="binding-sample" label={[t('sampleValue'), formatUnit(unit)].filter(Boolean).join(' · ')}
          description={t('sampleHelp')} value={sample} onChange={setSample} />
        {trial && <PreviewState piece={trial} label={t('sampleState')} />}
      </div>
    </div>
  );
}

function PreviewState({ piece, label, problem }: { piece: SymbolState; label: string; problem?: ReturnType<typeof bindingProblem> }) {
  const { t } = useTranslation('buildings');
  return (
    <div role="group" aria-label={label} className="flex items-center gap-3">
      {!problem && <span aria-hidden className="block size-12 shrink-0"><BindingArt piece={piece} /></span>}
      <div aria-live="polite" className="min-w-0 wrap-anywhere">
        <p className="text-xs text-muted-foreground">{label}</p>
        <p className="text-sm font-medium">
          {problem ? t(`equipment_${problem}`) : equipmentText(piece, t)}
          {!problem && piece.level && ` · ${t(`level_${piece.level}`)}`}
        </p>
      </div>
    </div>
  );
}
