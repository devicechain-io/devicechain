// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The form over a recipe: what the devices report, when to raise an alarm, and which dashboard to
// start with. It judges nothing itself; the service's diagnostics are shown above it.
import { Plus, Trash2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { NumberField } from '@/components/ui/number-field';
import { SectionPanel } from '@/components/ui/section-panel';
import { Select, SelectItem } from '@/components/ui/select';
import { TokenField } from '@/components/ui/token-field';
import { formatDuration } from '@/lib/format';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/solutionSetup';
import { idInUse } from './attempt';
import {
  changeReading, COMPARISONS, DATA_TYPES, idSeed, LAYOUTS, MAX_ALARMS, MAX_READINGS, newAlarm, newReading, SEVERITIES, watch,
  type Alarm, type Reading, type Recipe,
} from './recipe';

const row = 'grid items-start gap-3 rounded-md border border-border p-3 sm:grid-cols-2 lg:grid-cols-4';

export function RecipeForm({ recipe, onChange }: { recipe: Recipe; onChange: (recipe: Recipe) => void }) {
  const { t } = useTranslation('solutionSetup');
  const setAlarm = (index: number, next: Alarm) =>
    onChange({ ...recipe, alarms: recipe.alarms.map((a, i) => (i === index ? next : a)) });

  return (
    <div className="space-y-4">
      <SectionPanel title={t('basics')}>
        <div className="grid gap-3 sm:grid-cols-2">
          <FormField label={t('name')}>
            <Input value={recipe.name} maxLength={80} onChange={(e) => onChange({ ...recipe, name: e.target.value })} />
          </FormField>
          <FormField label={t('id')} description={t('idHelp')}>
            <TokenField
              entityType="device-profile"
              value={recipe.token}
              seed={idSeed(recipe.name)}
              autoGenerate
              checkAvailability={async (token) => !(await idInUse(token))}
              onChange={(token) => onChange({ ...recipe, token })}
            />
          </FormField>
          <FormField label={t('description')}>
            <Input
              value={recipe.description ?? ''}
              maxLength={400}
              onChange={(e) => onChange({ ...recipe, description: e.target.value })}
            />
          </FormField>
          <FormField label={t('dashboard')} description={t(`layoutHelp_${recipe.dashboard}`)}>
            <Select value={recipe.dashboard} onChange={(dashboard) => onChange({ ...recipe, dashboard })}>
              {LAYOUTS.map((v) => <SelectItem key={v} value={v}>{t(`layout_${v}`)}</SelectItem>)}
            </Select>
          </FormField>
        </div>
      </SectionPanel>

      <SectionPanel
        title={t('readings')}
        description={t('readingsHelp')}
        action={
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={recipe.metrics.length >= MAX_READINGS}
            onClick={() => onChange({ ...recipe, metrics: [...recipe.metrics, newReading(recipe)] })}
          >
            <Plus /> {t('addReading')}
          </Button>
        }
      >
        <ul role="list" className="space-y-3">
          {recipe.metrics.map((m, i) => (
            <li key={i}>
              <ReadingRow
                reading={m}
                number={i + 1}
                onChange={(next) => onChange(changeReading(recipe, i, next))}
                onRemove={() => onChange({
                  ...recipe,
                  metrics: recipe.metrics.filter((_, j) => j !== i),
                  alarms: recipe.alarms.map((a) => (a.metric === m.key ? { ...a, metric: '' } : a)),
                })}
              />
            </li>
          ))}
        </ul>
      </SectionPanel>

      <SectionPanel
        title={t('alarms')}
        description={t('alarmsHelp')}
        action={
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={recipe.alarms.length >= MAX_ALARMS || recipe.metrics.length === 0}
            onClick={() => onChange({ ...recipe, alarms: [...recipe.alarms, newAlarm(recipe)] })}
          >
            <Plus /> {t('addAlarm')}
          </Button>
        }
      >
        <ul role="list" className="space-y-3">
          {recipe.alarms.map((a, i) => (
            <li key={a.key}>
              <AlarmRow
                alarm={a}
                number={i + 1}
                readings={recipe.metrics}
                onChange={(next) => setAlarm(i, next)}
                onRemove={() => onChange({ ...recipe, alarms: recipe.alarms.filter((_, j) => j !== i) })}
              />
            </li>
          ))}
        </ul>
      </SectionPanel>
    </div>
  );
}

function ReadingRow({ reading, number, onChange, onRemove }: {
  reading: Reading;
  number: number;
  onChange: (next: Reading) => void;
  onRemove: () => void;
}) {
  const { t } = useTranslation('solutionSetup');
  return (
    <fieldset className={row} aria-label={t('readingN', { n: number })}>
      <FormField label={t('readingName')}>
        <Input value={reading.name} maxLength={80} onChange={(e) => onChange({ ...reading, name: e.target.value })} />
      </FormField>
      <FormField label={t('readingKey')} description={t('readingKeyHelp')}>
        <Input value={reading.key} maxLength={32} onChange={(e) => onChange({ ...reading, key: e.target.value })} />
      </FormField>
      <FormField label={t('readingType')}>
        <Select value={reading.dataType} onChange={(dataType) => onChange({ ...reading, dataType })}>
          {DATA_TYPES.map((v) => <SelectItem key={v} value={v}>{t(`type_${v}`)}</SelectItem>)}
        </Select>
      </FormField>
      <div className="flex items-end gap-2">
        <div className="flex-1">
          <FormField label={t('unit')}>
            <Input value={reading.unit ?? ''} maxLength={16} onChange={(e) => onChange({ ...reading, unit: e.target.value })} />
          </FormField>
        </div>
        <RemoveButton label={t('removeReading', { n: number })} onClick={onRemove} />
      </div>
    </fieldset>
  );
}

function AlarmRow({ alarm, number, readings, onChange, onRemove }: {
  alarm: Alarm;
  number: number;
  readings: Reading[];
  onChange: (next: Alarm) => void;
  onRemove: () => void;
}) {
  const { t } = useTranslation('solutionSetup');
  const reading = readings.find((m) => m.key === alarm.metric);
  return (
    <fieldset className={row} aria-label={t('alarmN', { n: number })}>
      <FormField label={t('alarmName')}>
        <Input value={alarm.name} maxLength={80} onChange={(e) => onChange({ ...alarm, name: e.target.value })} />
      </FormField>
      <FormField label={t('alarmReading')}>
        <Select
          value={reading ? alarm.metric : ''}
          placeholder={t('chooseReading')}
          onChange={(key) => {
            const next = readings.find((m) => m.key === key);
            if (next) onChange(watch(alarm, next));
          }}
        >
          {readings.filter((m) => m.key).map((m, i) => <SelectItem key={i} value={m.key}>{m.name || m.key}</SelectItem>)}
        </Select>
      </FormField>
      {alarm.op === 'eq' ? (
        <FormField label={t('condition')}>
          <Select value={String(alarm.threshold ?? '')} onChange={(v) => onChange({ ...alarm, threshold: Number(v) })}>
            <SelectItem value="1">{t('isOn')}</SelectItem>
            <SelectItem value="0">{t('isOff')}</SelectItem>
          </Select>
        </FormField>
      ) : (
        <>
          <FormField label={t('condition')}>
            <Select value={alarm.op} onChange={(op) => onChange({ ...alarm, op })}>
              {COMPARISONS.map((v) => <SelectItem key={v} value={v}>{t(`op_${v}`)}</SelectItem>)}
            </Select>
          </FormField>
          <FormField label={reading?.unit ? t('limitIn', { unit: reading.unit }) : t('limit')}>
            <NumberField
              value={alarm.threshold ?? ''}
              onValueChange={(text) => onChange({ ...alarm, threshold: text === '' ? null : Number(text) })}
            />
          </FormField>
        </>
      )}
      <FormField label={t('forSeconds')} description={alarm.forSeconds ? t('forSecondsIs', { duration: formatDuration(alarm.forSeconds) }) : t('forSecondsHelp')}>
        <NumberField
          value={alarm.forSeconds ?? 0}
          min={0}
          max={86400}
          step={1}
          onValueChange={(text) => onChange({ ...alarm, forSeconds: Number(text) })}
        />
      </FormField>
      {/* On a wide row the bin stands under the readings' bins, at the end of the line. An on/off
          alarm has no limit, so its first line also holds the duration and this one starts the next. */}
      <div className={cn('flex items-end justify-between gap-2 lg:col-span-full', alarm.op !== 'eq' && 'lg:col-start-2')}>
        <div className={cn('flex-1', alarm.op === 'eq' ? 'lg:max-w-[calc((100%-2.25rem)/4)]' : 'lg:max-w-[calc((100%-1.5rem)/3)]')}>
          <FormField label={t('severity')}>
            <Select value={alarm.severity} onChange={(severity) => onChange({ ...alarm, severity })}>
              {SEVERITIES.map((v) => <SelectItem key={v} value={v}>{t(`severity_${v}`)}</SelectItem>)}
            </Select>
          </FormField>
        </div>
        <RemoveButton label={t('removeAlarm', { n: number })} onClick={onRemove} />
      </div>
    </fieldset>
  );
}

function RemoveButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <Button type="button" variant="ghost" size="icon" aria-label={label} tooltip={label} onClick={onClick}>
      <Trash2 />
    </Button>
  );
}
