// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Where the file's alarms go: the profile, one of its measurements for each reading, and an ID for
// each new rule.
import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, CheckCircle2 } from 'lucide-react';
import { Combobox } from '@/components/ui/combobox';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { HintText } from '@/components/ui/hint-text';
import { LoadingState } from '@/components/ui/loading-state';
import { SectionPanel } from '@/components/ui/section-panel';
import { TokenField } from '@/components/ui/token-field';
import type { PackageReading } from '@/lib/api/automation-packages';
import { listDeviceProfiles, listMetricDefinitions, type MetricDefinition } from '@/lib/api/device-management';
import { listAll } from '@/lib/api/list-all';
import { ENTITY_TYPE } from '@/lib/entity-types';
import { useQuery } from '@/lib/hooks/use-query';
import { recordLabel } from '@/lib/record-name';
import '@/i18n/lazy/automationPackages';
import '@/i18n/lazy/solutionSetup';
import { mismatch, sureMatches, type Choices, type PackageWork } from './work';

type Edit = (change: (choices: Choices) => Choices) => void;

export function TargetForm({ work, onEdit }: { work: PackageWork; onEdit: Edit }) {
  const { t } = useTranslation('automationPackages');
  const { choices, file } = work;
  const { data, loading, error, refetch } = useQuery(() => listAll((page) => listDeviceProfiles(page)));
  return (
    <SectionPanel title={t('targetTitle')} description={t('targetHelp')}>
      {loading && !data ? <LoadingState description={t('loadingProfiles')} />
        : error && !data ? <ErrorState description={error} onRetry={refetch} /> : (
          <div className="space-y-6">
            <FormField label={t('profile')} description={t('profileHelp')}>
              <Combobox
                allowClear={false}
                value={choices.profile}
                placeholder={t('chooseProfile')}
                options={(data?.results ?? []).map((p) => ({ value: p.token, label: recordLabel(p) }))}
                // Measurements and IDs belong to a profile, so another one starts without them.
                onChange={(profile) => onEdit((c) => (c.profile === profile ? c : { profile, metrics: {}, rules: {} }))}
              />
            </FormField>
            {choices.profile && <Readings key={choices.profile} readings={file.metrics} choices={choices} onEdit={onEdit} />}
            {choices.profile && (
              <fieldset key={`ids:${choices.profile}`} className="space-y-3">
                <legend className="text-sm font-semibold">{t('ruleIds')}</legend>
                <HintText size="md">{t('ruleIdsHelp')}</HintText>
                <div className="grid gap-4 sm:grid-cols-2">
                  {file.alarms.map(({ alarmKey }, i) => (
                    <FormField key={alarmKey} label={t('ruleIdFor', { alarm: alarmKey })} htmlFor={`package-rule-${i}`}>
                      <TokenField
                        id={`package-rule-${i}`}
                        entityType={ENTITY_TYPE.detectionRule}
                        // An ID is unique in the tenant, and the same file may go to several profiles.
                        seed={`${choices.profile} ${alarmKey}`}
                        value={choices.rules[alarmKey] ?? ''}
                        onChange={(token) => onEdit((c) => ({ ...c, rules: { ...c.rules, [alarmKey]: token } }))}
                      />
                    </FormField>
                  ))}
                </div>
              </fieldset>
            )}
          </div>
        )}
    </SectionPanel>
  );
}

function Readings({ readings, choices, onEdit }: { readings: readonly PackageReading[]; choices: Choices; onEdit: Edit }) {
  const { t } = useTranslation('automationPackages');
  const { current: metrics, error, refetch } = useQuery(() => listMetricDefinitions(choices.profile), [choices.profile]);

  // Fill in the matches that leave no doubt, once; a choice the person made or cleared is not touched.
  useEffect(() => {
    if (!metrics) return;
    const sure = Object.entries(sureMatches(readings, metrics)).filter(([key]) => choices.metrics[key] === undefined);
    if (sure.length > 0) onEdit((c) => ({ ...c, metrics: { ...Object.fromEntries(sure), ...c.metrics } }));
    // Only when the measurements arrive.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [metrics]);

  if (error) return <ErrorState description={error} onRetry={refetch} />;
  if (!metrics) return <LoadingState description={t('loadingReadings')} />;
  const measured = metrics.filter((m) => !m.calculated);
  return (
    <fieldset className="space-y-3">
      <legend className="text-sm font-semibold">{t('readings')}</legend>
      <HintText size="md">{t('readingsHelp')}</HintText>
      <ul role="list" className="divide-y divide-border rounded-md border border-border">
        {readings.map((reading) => (
          <ReadingRow
            key={reading.key}
            reading={reading}
            metrics={measured}
            value={choices.metrics[reading.key] ?? ''}
            onChange={(key) => onEdit((c) => ({ ...c, metrics: { ...c.metrics, [reading.key]: key } }))}
          />
        ))}
      </ul>
    </fieldset>
  );
}

function ReadingRow({ reading, metrics, value, onChange }: {
  reading: PackageReading;
  metrics: readonly MetricDefinition[];
  value: string;
  onChange: (key: string) => void;
}) {
  const { t } = useTranslation('automationPackages');
  const kind = useKind();
  const local = metrics.find((m) => m.metricKey === value);
  const differs = local && mismatch(reading, local);
  const bad = differs && (differs.type || differs.unit);
  return (
    <li className="grid gap-3 p-3 text-sm sm:grid-cols-2">
      <div className="min-w-0">
        <p className="text-xs text-muted-foreground">{t('inFile')}</p>
        <p className="font-medium wrap-anywhere">{reading.key}</p>
        <p>{kind(reading.dataType, reading.unit)}</p>
      </div>
      <div className="min-w-0 space-y-1">
        <p className="text-xs text-muted-foreground">{t('inProfile')}</p>
        <Combobox
          ariaLabel={t('readingFor', { reading: reading.key })}
          value={value}
          placeholder={t('chooseReading')}
          options={metrics.map((m) => ({
            value: m.metricKey, label: recordLabel({ token: m.metricKey, name: m.name }), description: kind(m.dataType, m.unit),
          }))}
          onChange={onChange}
        />
        {local && <p>{kind(local.dataType, local.unit)}</p>}
        {differs && (
          <p className="flex items-start gap-1.5">
            {bad
              ? <AlertTriangle aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
              : <CheckCircle2 aria-hidden className="mt-0.5 size-4 shrink-0 text-success" />}
            {t(differs.type && differs.unit ? 'bothDiffer' : differs.type ? 'typeDiffers' : differs.unit ? 'unitDiffers' : 'sameKind')}
          </p>
        )}
      </div>
    </li>
  );
}

const NAMED_TYPES = ['DOUBLE', 'INT', 'BOOLEAN'];

/** "Decimal number · °C", also for a type this Console has no words for. */
function useKind() {
  const { t } = useTranslation(['automationPackages', 'solutionSetup']);
  return (dataType: string, unit?: string | null) =>
    [NAMED_TYPES.includes(dataType) ? t(`solutionSetup:type_${dataType}`) : dataType, unit || t('automationPackages:noUnit')].join(' · ');
}
