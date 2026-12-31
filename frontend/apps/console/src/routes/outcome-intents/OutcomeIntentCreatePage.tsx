// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { useRef, useState, type ReactNode } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useAuth } from '@/auth/AuthProvider';
import { AsyncCombobox } from '@/components/ui/async-combobox';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { IdField } from '@/components/ui/id-field';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { NumberField } from '@/components/ui/number-field';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { PageShell } from '@/components/ui/page-shell';
import { SectionPanel } from '@/components/ui/section-panel';
import { findOutcomeGroups, getOutcomeDevice } from '@/lib/api/outcome-equipment';
import { checkOutcomeIntent, listOutcomeIntents, publishOutcomeIntent, type OutcomeCheck } from '@/lib/api/outcome-intents';
import { optionOf, searchDevices } from '@/lib/api/pickers';
import { isCreateAddress } from '@/lib/create-address';
import { useQuery } from '@/lib/hooks/use-query';
import { StepUpPrompt } from '@/routes/approvals/shared';
import { outcomeAccess } from './access';
import { useOutcomeAction, usePreviewState } from './action';
import { RuleSummary, SafetyWarning } from './parts';
import { buildSpec, formatDecimal, formatScaled, fromScaled, readEquipment, readRule, toScaled, type OutcomeRule } from './spec';

const LIST = '/outcome-intents';

/** A new outcome intent, or with `?from=` the next version of one. */
export default function OutcomeIntentCreatePage() {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  const access = outcomeAccess(claims);
  const from = useSearchParams()[0].get('from') ?? '';
  const preview = usePreviewState(access.create);
  const reads = !!from && access.create && access.read;
  const base = useQuery(async () => reads ? (await listOutcomeIntents({ token: from, first: 1 })).rows[0] ?? null : null, [from, reads], [from, reads]);
  const form = access.create && preview !== 'upgrade';
  let body: ReactNode;
  if (!access.create) body = <Notice><p>{t(access.superuser ? 'superuserCreate' : 'createNeeds')}</p></Notice>;
  else if (!form) body = <Notice><p>{t('previewUpgrade')}</p></Notice>;
  else if (base.error) body = <ErrorState description={base.error} onRetry={base.refetch} />;
  else if (base.current === undefined) body = <LoadingState description={t('loading')} />;
  else body = <CreateForm key={from} known={base.current?.token} rule={readRule(base.current?.spec)} />;
  return <PageShell title={t('create')} description={t('createDescription')} banner="devices">
    <div className="space-y-4">{form && preview === 'unknown' && <Notice><p>{t('previewUnknown')}</p></Notice>}{body}{!form && <Button variant="outline" asChild><Link to={LIST}>{t('backToList')}</Link></Button>}</div>
  </PageShell>;
}

/** What was checked: publishing sends this, not what the form says by then. */
interface Checked { token: string; answer: OutcomeCheck }

function CreateForm({ known, rule }: { known?: string; rule: OutcomeRule | null }) {
  const { t } = useTranslation('outcomeIntents');
  const navigate = useNavigate();
  const confirm = useConfirm();
  const numbers = useNumberValidity();
  const { run, busy, failure, stepUp } = useOutcomeAction();
  const [device, setDevice] = useState(rule?.deviceToken ?? '');
  const [group, setGroup] = useState('');
  const [token, setToken] = useState(known ?? '');
  const [low, setLow] = useState(rule ? fromScaled(rule.low, rule.scale) : '');
  const [high, setHigh] = useState(rule ? fromScaled(rule.high, rule.scale) : '');
  const [checked, setChecked] = useState<Checked | null>(null);
  const [unconfirmed, setUnconfirmed] = useState(false);
  // Counts the edits, so that an answer about something older is dropped.
  const edits = useRef(0);
  const touched = () => { edits.current++; setChecked(null); setUnconfirmed(false); };
  const edit = (set: (value: string) => void) => (value: string) => { touched(); set(value); };

  const target = useQuery(() => device ? getOutcomeDevice(device) : Promise.resolve(null), [device], [device]);
  const groups = useQuery(() => device ? findOutcomeGroups(device) : Promise.resolve(null), [device], [device]);
  const profile = target.current?.deviceType.profile;
  const declaration = profile?.activeProfileVersion?.outcome;
  const equipment = readEquipment(declaration);
  const found = groups.current;
  const choices = found ? found.limited && !found.matching.length ? found.published : found.matching : [];
  const chosen = choices.find(g => g.token === group) ?? (choices.length === 1 && !found?.limited ? choices[0] : undefined);

  const scale = equipment?.scale ?? '1';
  const [lowest, highest] = [low, high].map(value => value.trim() ? toScaled(value, scale) : '');
  const outside = (value: string) => BigInt(value) < BigInt(equipment!.plausibleMin) || BigInt(value) > BigInt(equipment!.plausibleMax);
  const bandProblem = !equipment ? '' : lowest === null || highest === null ? 'bandExact'
    : [lowest, highest].some(value => value && outside(value)) ? 'bandOutside'
      : lowest && highest && BigInt(lowest) > BigInt(highest) ? 'bandOrder' : '';
  const ready = !!declaration && !!equipment && !!chosen && !!token.trim() && !isCreateAddress(token) && !!lowest && !!highest && !bandProblem && !numbers.unreadable;
  const smallest = equipment && `${formatScaled('1', scale)} ${equipment.unit}`;
  const setting = (value: string) => `${formatDecimal(value)} ${equipment!.settingUnit}`;

  const check = () => run(async () => {
    const [mine, id] = [++edits.current, token.trim()];
    setChecked(null); setUnconfirmed(false);
    const answer = await checkOutcomeIntent(id, buildSpec(declaration!, {
      groupToken: chosen!.token, groupVersion: chosen!.activeVersion!, deviceToken: device, low: lowest!, high: highest!,
    }));
    if (mine !== edits.current) return;
    setChecked({ token: id, answer });
    // What was refused may have changed since it was read.
    if (!answer.trialAllowed) { target.refetch(); groups.refetch(); }
  });
  const publish = ({ token: id, answer }: Checked) => run(async () => {
    const previous = answer.nextVersion - 1;
    if (previous > 0 && !(await confirm({ title: t('publishTitle', { version: previous }), description: t('replaces', { version: previous }), confirmLabel: t('publish'), destructive: false }))) return;
    try {
      const { version } = await publishOutcomeIntent(id, answer);
      navigate(`${LIST}/${encodeURIComponent(id)}?version=${version}`);
    } catch (err) { setChecked(null); setUnconfirmed(true); throw err; }
  });

  let deviceSays: ReactNode = null;
  if (device && target.error) deviceSays = <ErrorState description={target.error} onRetry={target.refetch} />;
  else if (device && target.current === undefined) deviceSays = <LoadingState description={t('deviceLoading')} />;
  else if (device && !target.current) deviceSays = <Notice tone="error"><p>{t('deviceGone')}</p></Notice>;
  else if (device && !profile?.activeProfileVersion) deviceSays = <Notice><p>{t('noProfile')}</p></Notice>;
  else if (profile && !declaration) deviceSays = <Notice><p>{t('noEquipment', { name: profile.name || profile.token })}</p>
    <Link className="text-primary underline" to={`/device-profiles/${encodeURIComponent(profile.token)}`}>{t('openProfile')}</Link></Notice>;
  else if (device && !equipment) deviceSays = <Notice tone="error"><p>{t('ruleUnreadable')}</p></Notice>;
  else if (equipment) deviceSays = <p className="text-sm">{t('equipmentSentence', { measurement: equipment.measurement, setting: equipment.configKey,
    min: formatDecimal(equipment.minSetting), max: setting(equipment.maxSetting), step: setting(equipment.step) })}</p>;

  let groupSays: ReactNode = null;
  if (equipment && groups.error) groupSays = <ErrorState description={groups.error} onRetry={groups.refetch} />;
  else if (equipment && !found) groupSays = <LoadingState description={t('groupLoading')} />;
  else if (equipment && !choices.length) groupSays = <Notice><p>{t('groupNone')}</p><Link className="text-primary underline" to="/browse">{t('openBrowse')}</Link></Notice>;
  else if (equipment && found) groupSays = <FormField label={t('group')} htmlFor="oi-group" description={t(found.limited ? 'groupLimited' : 'groupHelp')}>
    <Combobox id="oi-group" value={chosen?.token ?? ''} onChange={edit(setGroup)} allowClear={false} disabled={busy} placeholder={t('groupPick')}
      options={choices.map(g => ({ ...optionOf(g), description: t('versioned', { id: g.token, version: g.activeVersion }) }))} />
  </FormField>;

  return <NumberValidityScope validity={numbers}><div className="space-y-4">
    <SectionPanel title={t('device')}><div className="space-y-4">
      <FormField label={t('device')} htmlFor="oi-device">
        <AsyncCombobox id="oi-device" value={device} onChange={edit(value => { setDevice(value); setGroup(''); })} search={searchDevices}
          placeholder={t('pickDevice')} allowClear={false} disabled={busy} />
      </FormField>
      {deviceSays}
      {groupSays}
    </div></SectionPanel>
    {equipment && <SectionPanel title={t('wantedRange')} description={t('bandHelp', { measurement: equipment.measurement,
      low: formatScaled(equipment.plausibleMin, scale), high: `${formatScaled(equipment.plausibleMax, scale)} ${equipment.unit}`, step: smallest })}>
      {/* A number field hands on only what it can read. Any other text in it also ends the check. */}
      <div className="space-y-4" onChange={touched}>
        <FormRow>
          <FormField label={t('inUnit', { label: t('bandLow'), unit: equipment.unit })} htmlFor="oi-low"><NumberField id="oi-low" value={low} onValueChange={edit(setLow)} disabled={busy} /></FormField>
          <FormField label={t('inUnit', { label: t('bandHigh'), unit: equipment.unit })} htmlFor="oi-high"><NumberField id="oi-high" value={high} onValueChange={edit(setHigh)} disabled={busy} /></FormField>
        </FormRow>
        {bandProblem && <p role="alert" className="text-sm text-destructive">{t(bandProblem, { step: smallest })}</p>}
        <IdField id="oi-token" entityType="outcome-intent" value={token} onChange={edit(setToken)} seed={`${device} ${equipment.measurement}`} locked={!!known} besideCreatePage description={t('idHelp')} />
      </div>
    </SectionPanel>}
    {checked && <CheckResult answer={checked.answer} />}
    {failure && <ErrorBanner message={failure} />}
    {unconfirmed && <p role="status" className="text-sm">{t('publishRefused')}</p>}
    {stepUp && <StepUpPrompt path={`${LIST}/new`} />}
    <div className="space-y-2">
      <div className="flex flex-wrap gap-2">
        {ready && checked?.answer.trialAllowed && <Button disabled={busy} onClick={() => void publish(checked)}>{t('publish')}</Button>}
        <Button variant={checked ? 'outline' : 'default'} loading={busy && !checked} disabled={busy || !ready} disabledReason={numbers.unreadable ? t('common:numberFieldsUnreadable') : null} onClick={() => void check()}>{t('check')}</Button>
        <Button variant="ghost" asChild><Link to={known ? `${LIST}/${encodeURIComponent(known)}` : LIST}>{t('common:cancel')}</Link></Button>
      </div>
      <p className="text-xs text-muted-foreground">{t('checkHelp')}</p>
    </div>
  </div></NumberValidityScope>;
}

function CheckResult({ answer }: { answer: OutcomeCheck }) {
  const { t } = useTranslation('outcomeIntents');
  const reasons = <ul className="list-disc space-y-1 ps-5">{answer.reasons.map(code => <li key={code}>{t(`error_${code}`, { defaultValue: t('reasonUnknown') })} <span className="font-mono text-xs">{code}</span></li>)}</ul>;
  if (!answer.trialAllowed) return <SectionPanel title={t('checkTitle')}><Notice tone="error" role="alert" title={t('checkRefused')}>
    {reasons}
    {answer.reasons.includes('TARGET_CHANGED') && <p>{t('checkTargetHelp')}</p>}
    {answer.reasons.includes('BASELINE_CHANGED') && <p>{t('checkBaselineHelp')}</p>}
  </Notice></SectionPanel>;
  return <SectionPanel title={t('checkTitle')}><div className="space-y-4">
    <p role="status" className="text-sm font-medium">{t('checkOk', { version: answer.nextVersion })}</p>
    {answer.nextVersion > 1 && <Notice><p>{t('replaces', { version: answer.nextVersion - 1 })}</p></Notice>}
    <Notice><p>{t('startLater')}</p>{answer.reasons.length > 0 && <><p>{t('checkReasons')}</p>{reasons}</>}</Notice>
    <SafetyWarning />
    <RuleSummary spec={answer.canonicalSpec} />
  </div></SectionPanel>;
}
