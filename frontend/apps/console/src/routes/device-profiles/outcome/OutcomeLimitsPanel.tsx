// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The outcome limits of a device profile: how one setting of this equipment may be adjusted to keep one
// reading in a range. Like the other tabs it edits the draft; a device follows the published version.
import '@/i18n/lazy/outcomeIntents';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { hasAuthority, isScoped } from '@devicechain/client';
import { serverErrorCode } from '@/i18n/signInError';
import { useAuth } from '@/auth/AuthProvider';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { Disclosure } from '@/components/ui/disclosure';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { NumberField } from '@/components/ui/number-field';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { SectionPanel } from '@/components/ui/section-panel';
import { Select, SelectItem } from '@/components/ui/select';
import { useToast } from '@/components/ui/toast';
import { listMetricDefinitions, type MetricDefinition } from '@/lib/api/device-management';
import { clearProfileOutcome, getProfileOutcome, setProfileOutcome, type ProfileOutcome } from '@/lib/api/outcome-equipment';
import { useQuery } from '@/lib/hooks/use-query';
import { errMessage } from '@/routes/common';
import { formatScaled } from '@/routes/outcome-intents/spec';
import { buildLimits, EMPTY, readLimits, sameLimits, type Field, type LimitsForm, type Problem } from './model';

const DEVICE_WRITE = 'device:write';
const SCALES = ['1', '10', '100', '1000'];
const DIRECTIONS = [['DIRECT', 'effectDirect'], ['INVERSE', 'effectInverse']] as const;

export function OutcomeLimitsPanel({ profileToken, activeVersion }: { profileToken: string; activeVersion: number | null }) {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  const deps = [profileToken, activeVersion];
  const profile = useQuery(() => getProfileOutcome(profileToken), deps, deps);
  const metrics = useQuery(() => listMetricDefinitions(profileToken), deps, deps);
  const canWrite = claims?.typ === 'access' && hasAuthority(claims, DEVICE_WRITE) && !isScoped(claims);
  const [p, m] = [profile.current, metrics.current];
  const error = profile.error ?? metrics.error;
  if (error) return <ErrorState description={error} onRetry={() => { profile.refetch(); metrics.refetch(); }} />;
  if (p === undefined || m === undefined) return <LoadingState description={t('eqLoading')} />;
  if (!p) return <ErrorState description={t('profileGone')} />;
  return <Limits profile={p} metrics={m} canWrite={canWrite} />;
}

function Limits({ profile, metrics, canWrite }: { profile: ProfileOutcome; metrics: MetricDefinition[]; canWrite: boolean }) {
  const { t } = useTranslation('outcomeIntents');
  const { toast } = useToast();
  const confirm = useConfirm();
  const [saved, setSaved] = useState(profile.outcome ?? null);
  const [form, setForm] = useState<LimitsForm>(() => (profile.outcome && readLimits(profile.outcome)) || EMPTY);
  const [dirty, setDirty] = useState(false);
  const [problems, setProblems] = useState<Partial<Record<Field, Problem>>>({});
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  // No operation says whether outcome intents are switched on here. A refused save does.
  const [switchedOff, setSwitchedOff] = useState(false);
  const numbers = useNumberValidity();
  const canEdit = canWrite && !switchedOff;

  const active = profile.activeProfileVersion;
  const status = !saved ? active?.outcome ? 'eqCleared' : 'eqNone' : active?.outcome && sameLimits(saved, active.outcome) ? 'eqSame' : 'eqDraft';
  const unreadable = !!saved && !dirty && !readLimits(saved);
  // Only what the device itself reports as a number with a unit can be compared.
  const readings = metrics.filter(metric => !metric.calculated && !!metric.unit && ['INT', 'DOUBLE'].includes(metric.dataType));
  const keys = profile.configurationDeclaration.filter(key => key.valueType === 'LONG').map(key => key.key);
  const unitOf = (key: string) => readings.find(metric => metric.metricKey === key)?.unit ?? '';
  const units = { reading: unitOf(form.measurement), setting: unitOf(form.settingMeasurement) };

  const act = async (send: () => Promise<void>) => {
    setBusy(true); setError('');
    try { await send(); } catch (err) {
      if (serverErrorCode(err) === 'FEATURE_SWITCHED_OFF') setSwitchedOff(true); else setError(errMessage(err));
    } finally { setBusy(false); }
  };
  const save = () => {
    if (numbers.unreadable) return;
    const built = buildLimits(form, units);
    if ('problems' in built) { setProblems(built.problems); setError(t('eqFix')); return; }
    void act(async () => {
      setSaved((await setProfileOutcome(profile.token, built.document)).outcome ?? null);
      setDirty(false); toast(t('eqSaved'));
    });
  };
  const clear = () => void act(async () => {
    if (!(await confirm({ title: t('eqClearTitle'), description: t('eqClearConfirm'), confirmLabel: t('eqClear') }))) return;
    await clearProfileOutcome(profile.token);
    setSaved(null); setForm(EMPTY); setProblems({}); setDirty(false); toast(t('eqClearedNow'));
  });

  const set = (field: Field) => (value: string) => {
    setForm(old => ({ ...old, [field]: value })); setDirty(true); setError('');
    setProblems(({ [field]: _, ...rest }) => rest);
  };
  const field = (name: Field, label: string, control: React.ReactNode, help?: string) => <FormField label={label} htmlFor={`eq-${name}`} description={help}>
    {control}
    {problems[name] && <p id={`eq-${name}-problem`} className="text-xs text-destructive">{t(problems[name])}</p>}
  </FormField>;
  const number = (name: Field, label: string, unit?: string, help?: string) => field(name, unit ? t('inUnit', { label, unit }) : label,
    <NumberField id={`eq-${name}`} value={form[name]} onValueChange={set(name)} aria-invalid={!!problems[name]} aria-describedby={problems[name] && `eq-${name}-problem`} />, help);
  const choice = (name: Field, label: string, options: (readonly [string, string])[], help?: string) => field(name, label,
    <Select id={`eq-${name}`} value={form[name]} onChange={set(name)} disabled={!canEdit || busy}>
      {!form[name] && <SelectItem value="">{t('eqChoose')}</SelectItem>}
      {/* What is stored stays visible when the draft no longer offers it. */}
      {(form[name] && !options.some(([value]) => value === form[name]) ? [[form[name], form[name]] as const, ...options] : options)
        .map(([value, words]) => <SelectItem key={value} value={value}>{words}</SelectItem>)}
    </Select>, help);
  const metricOptions = readings.map(metric => [metric.metricKey, t('inUnit', { label: metric.name || metric.metricKey, unit: metric.unit })] as const);
  const scaleOptions = (own: string, unit: string) => [...new Set([...SCALES, ...own ? [own] : []])].map(scale => [scale, `${formatScaled('1', scale)} ${unit}`.trim()] as const);

  const input = {
    measurement: choice('measurement', t('eqMeasurement'), metricOptions),
    scale: choice('scale', t('eqScale'), scaleOptions(form.scale, units.reading), t('eqScaleHelp')),
    plausibleMin: number('plausibleMin', t('eqPlausibleMin'), units.reading),
    plausibleMax: number('plausibleMax', t('eqPlausibleMax'), units.reading, t('eqPlausibleHelp')),
    configKey: choice('configKey', t('eqConfigKey'), keys.map(key => [key, key] as const)),
    direction: choice('direction', t('eqDirection'), DIRECTIONS.map(([value, words]) => [value, t(words)] as const)),
    settingMeasurement: choice('settingMeasurement', t('eqReport'), metricOptions, t('eqReportHelp')),
    settingScale: choice('settingScale', t('eqReportScale'), scaleOptions(form.settingScale, units.setting)),
    minSetting: number('minSetting', t('eqMin'), units.setting),
    maxSetting: number('maxSetting', t('eqMax'), units.setting),
    step: number('step', t('eqStep'), units.setting),
    maxMovement: number('maxMovement', t('eqMovement'), units.setting, t('eqMovementHelp')),
    maxPosts: number('maxPosts', t('eqPosts'), undefined, t('eqPostsHelp')),
    minIntervalSeconds: number('minIntervalSeconds', t('eqInterval'), undefined, t('eqIntervalHelp')),
    settleSeconds: number('settleSeconds', t('eqSettle'), undefined, t('eqSettleHelp')),
    minProgress: number('minProgress', t('eqProgress'), units.reading),
    responseDeadlineSeconds: number('responseDeadlineSeconds', t('eqDeadline'), undefined, t('eqDeadlineHelp')),
    maxAgeSeconds: number('maxAgeSeconds', t('eqMaxAge'), undefined, t('eqMaxAgeHelp')),
  };

  return <div className="space-y-4">
    <div className="flex flex-wrap items-start justify-between gap-4">
      <div className="space-y-2">
        <h2 className="text-base font-semibold">{t('eqTitle')}</h2>
        <p className="max-w-prose text-sm text-muted-foreground">{t('eqDescription')}</p>
        <Badge variant={status === 'eqSame' ? 'success' : status === 'eqNone' ? 'outline' : 'warning'}>{t(status, { version: active?.version })}</Badge>
      </div>
      {canEdit && <div className="flex flex-wrap gap-2">
        {!unreadable && <Button onClick={save} loading={busy} disabled={busy || !dirty || numbers.unreadable} disabledReason={numbers.unreadable ? t('common:numberFieldsUnreadable') : null}>{t('eqSave')}</Button>}
        <Button variant="outline" onClick={clear} disabled={busy || !saved}>{t('eqClear')}</Button>
      </div>}
    </div>
    {!canWrite && <p className="text-sm text-muted-foreground">{t('eqReadOnly')}</p>}
    {canWrite && switchedOff && <Notice><p>{t('eqOff')}</p></Notice>}
    {error && <ErrorBanner message={error} />}
    {unreadable ? <>
      <Notice><p>{t('eqUnreadable')}</p></Notice>
      <Disclosure summary={t('document')}><pre tabIndex={0} className="mt-2 max-h-80 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-3 text-xs">{saved}</pre></Disclosure>
    </> : !saved && canWrite && switchedOff ? null : !saved && (readings.length < 2 || !keys.length) ? <Notice><p>{t('eqPrepare')}</p></Notice>
      : !saved && !canWrite ? null : <NumberValidityScope validity={numbers}><fieldset disabled={!canEdit || busy} className="m-0 min-w-0 space-y-4 border-0 p-0">
        <legend className="sr-only">{t('eqTitle')}</legend>
        <SectionPanel title={t('eqReading')}><div className="space-y-4">
          <FormRow>{input.measurement}{input.scale}</FormRow>
          <FormRow>{input.plausibleMin}{input.plausibleMax}</FormRow>
        </div></SectionPanel>
        <SectionPanel title={t('eqSetting')}><div className="space-y-4">
          <FormRow>{input.configKey}{input.direction}</FormRow>
          <FormRow>{input.settingMeasurement}{input.settingScale}</FormRow>
          <FormRow>{input.minSetting}{input.maxSetting}</FormRow>
          <FormRow cols={3}>{input.step}{input.maxMovement}{input.maxPosts}</FormRow>
        </div></SectionPanel>
        <SectionPanel title={t('eqTiming')}><div className="space-y-4">
          <FormRow>{input.minIntervalSeconds}{input.settleSeconds}</FormRow>
          <FormRow>{input.minProgress}{input.responseDeadlineSeconds}</FormRow>
          <FormRow>{input.maxAgeSeconds}</FormRow>
        </div></SectionPanel>
      </fieldset></NumberValidityScope>}
  </div>;
}
