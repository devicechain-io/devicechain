// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { Badge, type BadgeProps } from '@/components/ui/badge';
import { Detail, DetailList } from '@/components/ui/detail-list';
import { Disclosure } from '@/components/ui/disclosure';
import { Notice } from '@/components/ui/notice';
import { Progress } from '@/components/ui/progress';
import type { OutcomeTrial } from '@/lib/api/outcome-intents';
import { formatDateTime, formatDuration, formatNumber } from '@/lib/format';
import { Digest } from '@/routes/approvals/ReviewFrame';
import { formatDecimal, formatScaled, readRule } from './spec';
import { reasonKey, wasRefused, TRIAL_MINUTES, type Stage } from './state';

/** What this must never be used for. Shown before publishing, on the review and directly above Start. */
export function SafetyWarning() {
  const { t } = useTranslation('outcomeIntents');
  return <Notice><p>{t('safety')}</p></Notice>;
}

const VARIANT: Partial<Record<Stage | 'offerExpired', BadgeProps['variant']>> = { active: 'success', due: 'warning', awaiting: 'warning', unknown: 'destructive', lapsed: 'warning', trialRefused: 'destructive', retired: 'outline' };
export function StageBadge({ stage }: { stage: Stage | 'offerExpired' }) {
  const { t } = useTranslation('outcomeIntents');
  return <Badge variant={VARIANT[stage] ?? 'secondary'}>{t(stage === 'unknown' ? 'runsUnknownTitle' : `stage_${stage}`)}</Badge>;
}

/** The facts of a rule or a trial: beside their labels, and below them on a phone, where both are too long. */
export function Facts({ children }: { children: ReactNode }) {
  return <DetailList className="grid gap-x-6 gap-y-0.5 text-sm wrap-anywhere sm:grid-cols-[auto_1fr] sm:gap-y-2 max-sm:[&>dd]:mb-2">{children}</DetailList>;
}

/** The rule in one sentence, then every limit it carries, then the document itself. */
export function RuleSummary({ spec }: { spec: string }) {
  const { t } = useTranslation('outcomeIntents');
  const rule = readRule(spec);
  const document = <Disclosure summary={t('document')}>
    <pre tabIndex={0} className="mt-2 max-h-80 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-3 text-xs">{spec}</pre>
  </Disclosure>;
  if (!rule) return <div className="space-y-3"><Notice tone="error"><p>{t('ruleUnreadable')}</p></Notice>{document}</div>;
  const reading = (value: string) => `${formatScaled(value, rule.scale)} ${rule.unit}`;
  const setting = (value: string) => `${formatDecimal(value)} ${rule.settingUnit}`;
  const seconds = (value: string) => formatDuration(Number(value), 4) || value;
  const range = (low: string, high: string) => t('range', { low, high });
  return <div className="space-y-4">
    <p className="text-sm">{t('ruleSentence', {
      measurement: rule.measurement, low: formatScaled(rule.low, rule.scale), high: reading(rule.high), setting: rule.configKey, step: setting(rule.step),
    })}</p>
    <Facts>
      <Detail label={t('device')}><Link className="text-primary underline" to={`/devices/${encodeURIComponent(rule.deviceToken)}`}>{rule.deviceToken}</Link></Detail>
      <Detail label={t('group')}>{t('versioned', { id: rule.groupToken, version: rule.groupVersion })}</Detail>
      <Detail label={t('wantedRange')}>{range(formatScaled(rule.low, rule.scale), reading(rule.high))}</Detail>
      <Detail label={t('setting')}>{rule.configKey}</Detail>
      <Detail label={t('settingLimits')}>{range(formatDecimal(rule.minSetting), setting(rule.maxSetting))}</Detail>
      <Detail label={t('effect')}>{t(rule.direction === 'INVERSE' ? 'effectInverse' : 'effectDirect')}</Detail>
      <Detail label={t('settingReport')}>{rule.settingMeasurement.name}</Detail>
      <Detail label={t('dailyChanges')}>{formatDecimal(rule.maxPosts)}</Detail>
      <Detail label={t('dailyMovement')}>{setting(rule.maxMovement)}</Detail>
      <Detail label={t('interval')}>{seconds(rule.minIntervalSeconds)}</Detail>
      <Detail label={t('settle')}>{seconds(rule.settleSeconds)}</Detail>
      <Detail label={t('response')}>{t('responseValue', { progress: reading(rule.minProgress), time: seconds(rule.responseDeadlineSeconds) })}</Detail>
      <Detail label={t('maxAge')}>{seconds(rule.maxAgeSeconds)}</Detail>
      <Detail label={t('plausible')}>{range(formatScaled(rule.plausibleMin, rule.scale), reading(rule.plausibleMax))}</Detail>
      <Detail label={t('profileVersion')}>{rule.profileVersion}</Detail>
    </Facts>
    {document}
  </div>;
}

/** What a trial recorded, live or as it was frozen for a review. */
export function TrialFacts({ trial, spec }: { trial: OutcomeTrial; spec: string }) {
  const { t } = useTranslation('outcomeIntents');
  const refused = wasRefused(trial);
  const unit = readRule(spec)?.settingUnit;
  return <div className="space-y-4">
    <div className="space-y-2">
      <p className="text-sm">{t('coverage', { covered: formatNumber(trial.coveredMinutes), total: formatNumber(TRIAL_MINUTES), gap: formatNumber(trial.longestGapMinutes) })}</p>
      <Progress aria-label={t('coverageLabel')} value={trial.coveredMinutes} max={TRIAL_MINUTES} />
    </div>
    <Facts>
      <Detail label={t('since')}>{formatDateTime(trial.since)}</Detail>
      <Detail label={t('lastDecision')}>{formatDateTime(trial.lastAt)}</Detail>
      <Detail label={t('baseline')}>{formatDecimal(trial.baseline)} {unit}</Detail>
      <Detail label={t('decisionsDigest')}><Digest value={trial.decisionsDigest} /></Detail>
    </Facts>
    <div className="grid gap-4 sm:grid-cols-2">
      <Counts title={t('decisions')} empty={t('noDecisions')} rows={trial.actions.map(a => ({ ...a, words: t(`action_${a.code}`, { defaultValue: a.code }) }))} />
      <Counts title={t('reasons')} empty={t('noReasons')} rows={trial.reasons.map(r => ({ ...r, words: t(reasonKey(r.code, refused)) }))} />
    </div>
  </div>;
}

function Counts({ title, empty, rows }: { title: string; empty: string; rows: { code: string; count: number; words: string }[] }) {
  return <div className="min-w-0 space-y-2">
    <h3 className="text-sm font-semibold">{title}</h3>
    {rows.length ? <ul className="space-y-1.5 text-sm">{rows.map(row => <li key={row.code} className="flex items-baseline justify-between gap-4">
      <span className="min-w-0 wrap-anywhere">{row.words} <span className="font-mono text-xs text-muted-foreground">{row.code}</span></span>
      <span className="tabular-nums">{formatNumber(row.count)}</span>
    </li>)}</ul> : <p className="text-sm text-muted-foreground">{empty}</p>}
  </div>;
}
