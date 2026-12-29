// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the file would add to the chosen profile, alarm by alarm: what it does, how it was tested,
// what stands in its way, and any rule already there beside it. Each rule is added on its own.
import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Disclosure } from '@/components/ui/disclosure';
import { Notice } from '@/components/ui/notice';
import { SectionPanel } from '@/components/ui/section-panel';
import type { PackageAlarm, PackagePlan } from '@/lib/api/automation-packages';
import type { DetectionRule, MetricDefinition } from '@/lib/api/device-management';
import { AREA, useAreaAbsent } from '@/lib/capabilities';
import { formatDuration } from '@/lib/format';
import { recordLabel, recordName } from '@/lib/record-name';
import { StatusBadge } from '@/routes/common';
import { AlarmChecks, conditionText } from '@/routes/solution-setup/AlarmText';
import '@/i18n/lazy/automationPackages';
import '@/i18n/lazy/solutionSetup';
import { alarmTerms, type AlarmTerms } from './compare';

/** What stands in the way of every alarm alike is said once, with the page that resolves it. */
const PROFILE_WIDE: Record<string, string | null> = {
  NOT_PUBLISHED: 'versions', NOT_PROTECTED: 'change-review', DRAFT_NOT_CLEAN: 'change-review', ALARMS_NOT_ALLOWED: null, RULE_LIMIT: 'detection-rules',
};
const LINK = 'font-medium text-primary underline-offset-4 hover:underline';
const NOTIFICATIONS_PATH = '/notification-policies';
const NOTIFICATION_READ = 'notification:read';

export const profileTab = (profile: string, tab: string) => `/device-profiles/${encodeURIComponent(profile)}?tab=${tab}`;

/** The sentence every person sees before adding a rule, with the way to the notifications it speaks of. */
export function NotificationNote() {
  const { t } = useTranslation(['automationPackages', 'nav']);
  const { claims } = useAuth();
  const absent = useAreaAbsent(AREA.notificationManagement);
  return (
    <p>
      {t('automationPackages:notifications')}
      {!absent && hasAuthority(claims, NOTIFICATION_READ) && <> <Link className={LINK} to={NOTIFICATIONS_PATH}>{t('nav:notificationPolicies')}</Link></>}
    </p>
  );
}

export interface Checked {
  plan: PackagePlan;
  /** The profile's rules at the time of the check, and its measurements for their names and units. */
  rules: readonly DetectionRule[];
  metrics: readonly MetricDefinition[];
}

type Standing = 'present' | 'ready' | 'incomplete' | 'differs' | 'blocked';
const BADGES = { present: 'success', ready: 'default', incomplete: 'warning', differs: 'warning', blocked: 'warning' } as const;

function standing(alarm: PackageAlarm): Standing {
  if (alarm.alreadyPresent) return 'present';
  if (alarm.reviewedDigest) return 'ready';
  if (alarm.missing.length > 0) return 'incomplete';
  return alarm.refusals.includes('ALARM_KEY_IN_USE') ? 'differs' : 'blocked';
}

export function PlanResult({ checked, profile, busy, onAdd }: {
  checked: Checked;
  profile: string;
  busy: boolean;
  onAdd: (alarm: PackageAlarm) => void;
}) {
  const { t } = useTranslation('automationPackages');
  const { alarms } = checked.plan;
  const open = alarms.filter((a) => !a.alreadyPresent);
  const wide = Object.keys(PROFILE_WIDE).filter((code) => open.some((a) => (a.refusals as string[]).includes(code)))
    // A profile that was never published is never clean either; publishing it answers both.
    .filter((code, _, all) => code !== 'DRAFT_NOT_CLEAN' || !all.includes('NOT_PUBLISHED'));
  return (
    <SectionPanel title={t('resultTitle')} description={t('resultHelp')}>
      <div className="space-y-4">
        {wide.map((code) => (
          <Notice key={code} action={PROFILE_WIDE[code] && <Link className={LINK} to={profileTab(profile, PROFILE_WIDE[code])}>{t('openProfile')}</Link>}>
            <p>{t(`rule_${code}`)}</p>
          </Notice>
        ))}
        {open.length === 0 ? <p className="text-sm" role="status">{t('allPresent')}</p> : (
          <div className="space-y-1 text-sm">
            <p>{t('savedEnabled')}</p>
            <NotificationNote />
          </div>
        )}
        <ul role="list" className="space-y-4">
          {alarms.map((alarm) => <AlarmCard key={alarm.alarmKey} alarm={alarm} checked={checked} profile={profile} busy={busy} onAdd={onAdd} />)}
        </ul>
      </div>
    </SectionPanel>
  );
}

function AlarmCard({ alarm, checked, profile, busy, onAdd }: {
  alarm: PackageAlarm; checked: Checked; profile: string; busy: boolean; onAdd: (alarm: PackageAlarm) => void;
}) {
  const { t } = useTranslation('automationPackages');
  const { t: words } = useTranslation('solutionSetup');
  const state = standing(alarm);
  const unit = checked.plan.metrics.find((m) => m.key === alarm.metric)?.unit;
  const bound = checked.metrics.find((m) => m.metricKey === alarm.boundMetric);
  const reasons = alarm.alreadyPresent ? [] : [...new Set(alarm.refusals)].filter((code) => !(code in PROFILE_WIDE));
  const existing = alarm.existingRuleTokens.map((token) => checked.rules.find((r) => r.token === token)).filter((r) => r !== undefined);
  const sentence = words(alarm.forSeconds ? 'alarmSentenceFor' : 'alarmSentence', {
      name: alarm.alarmKey,
      severity: words(`severity_${alarm.severity}`),
      reading: bound ? recordName({ token: bound.metricKey, name: bound.name }) : alarm.metric,
      condition: conditionText(words, alarm.op, alarm.threshold, unit),
      duration: formatDuration(alarm.forSeconds),
    });
  const testsTitle = words('testsTitle');
  const testsHelp = words('testsHelp');
  const exactContent = words('exactContent');
  return (
    <li className="space-y-3 rounded-md border border-border p-4 text-sm" data-testid={`alarm-${alarm.alarmKey}`}>
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-semibold wrap-anywhere">{alarm.alarmKey}</h3>
        <Badge variant={BADGES[state]}>{t(`state_${state}`)}</Badge>
      </div>
      <p className="wrap-anywhere">
        {sentence}
      </p>
      {(alarm.missing.length > 0 || reasons.length > 0) && (
        <ul className="list-disc space-y-1 ps-5">
          {!alarm.alreadyPresent && alarm.missing.map((code) => <li key={code}>{t(`missing_${code}`)}</li>)}
          {reasons.map((code) => <li key={code}>{t(`rule_${code}`)}</li>)}
        </ul>
      )}
      {!alarm.alreadyPresent && existing.map((rule) => <Beside key={rule.token} alarm={alarm} rule={rule} checked={checked} profile={profile} />)}
      {alarm.checks.length > 0 && (
        <div className="space-y-1">
          <p className="font-medium">{testsTitle}</p>
          <p className="text-muted-foreground">{testsHelp}</p>
          <AlarmChecks checks={alarm.checks} op={alarm.op} unit={unit} />
        </div>
      )}
      {alarm.proposedDefinition && (
        <Disclosure summary={exactContent}>
          <pre className="mt-2 max-h-80 overflow-auto whitespace-pre-wrap rounded-md bg-muted p-3 text-xs wrap-anywhere">
            {JSON.stringify(JSON.parse(alarm.proposedDefinition), null, 2)}
          </pre>
        </Disclosure>
      )}
      {state === 'ready' && (
        <Button disabled={busy} aria-label={t('addLabel', { alarm: alarm.alarmKey })} onClick={() => onAdd(alarm)}>{t('add')}</Button>
      )}
    </li>
  );
}

const ROWS = ['reading', 'condition', 'hold', 'severity'] as const;

/** One rule of the profile beside the alarm it resembles, line by line. */
function Beside({ alarm, rule, checked, profile }: { alarm: PackageAlarm; rule: DetectionRule; checked: Checked; profile: string }) {
  const { t } = useTranslation('automationPackages');
  const { t: words } = useTranslation('solutionSetup');
  const metric = (key: string) => checked.metrics.find((m) => m.metricKey === key);
  const unit = checked.plan.metrics.find((m) => m.key === alarm.metric)?.unit;
  const local = alarmTerms(rule.definition);
  // `eq` reads as on or off, which only an on/off reading is.
  const readable = local && (local.op !== 'eq' || metric(local.metric)?.dataType === 'BOOLEAN') ? local : null;
  const name = (key: string) => recordName({ token: key, name: metric(key)?.name });
  const terms = (a: AlarmTerms, of: string | null | undefined): ReactNode[] => [
    name(a.metric), conditionText(words, a.op, a.threshold, of), a.forSeconds ? formatDuration(a.forSeconds) : t('atOnce'), words(`severity_${a.severity}`),
  ];
  const file = terms({ ...alarm, metric: alarm.boundMetric ?? alarm.metric }, unit);
  const here = readable && terms(readable, metric(readable.metric)?.unit);
  return (
    <div className="space-y-2 rounded-md bg-muted/40 p-3">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 wrap-anywhere">
        <span>{t('existingRule')}</span>
        <Link className={LINK} to={profileTab(profile, 'detection-rules')}>{recordLabel(rule)}</Link>
        <StatusBadge enabled={rule.enabled} />
      </div>
      {here ? (
        <div className="overflow-x-auto">
          <table className="w-full text-start">
            <thead>
              <tr className="text-xs text-muted-foreground">
                <td />
                <th scope="col" className="p-1 text-start font-medium">{t('inFile')}</th>
                <th scope="col" className="p-1 text-start font-medium">{t('inProfile')}</th>
              </tr>
            </thead>
            <tbody>
              {ROWS.map((row, i) => {
                const same = file[i] === here[i];
                return (
                  <tr key={row} className={same ? undefined : 'font-semibold'}>
                    <th scope="row" className="p-1 text-start font-normal text-muted-foreground">{t(`row_${row}`)}</th>
                    <td className="p-1">{file[i]}</td>
                    <td className="p-1">{here[i]}{!same && <span className="sr-only"> {t('differs')}</span>}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      ) : <p>{t('otherKind')}</p>}
      {rule.entityGroupToken && <p>{t('groupRule')}</p>}
      <p className="text-muted-foreground">{t('changeByHand')}</p>
    </div>
  );
}
