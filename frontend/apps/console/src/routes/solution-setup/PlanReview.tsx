// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What is about to be created, exactly: every resource, what each alarm did when it was tested,
// and the dashboard drawn with sample data. The documents shown are the ones that are sent.
import { useEffect, useMemo } from 'react';
import { CheckCircle2, XCircle } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { parseDashboardDefinition, SyntheticDataSource } from '@devicechain/dashboards';
import { DashboardRenderer } from '@devicechain/widgets';
import { Disclosure } from '@/components/ui/disclosure';
import { SectionPanel } from '@/components/ui/section-panel';
import type { SolutionCheck } from '@/lib/api/solution-setup';
import { formatDuration, formatExactNumber } from '@/lib/format';
import { defaultWidgetRegistry } from '@/routes/dashboards/editor/widgetRegistry';
import '@/i18n/lazy/solutionSetup';
import type { ApprovedPlan } from './attempt';
import { previewBindings, type Alarm, type Recipe } from './recipe';

export function PlanReview({ recipe, plan, checks }: { recipe: Recipe; plan: ApprovedPlan; checks: readonly SolutionCheck[] }) {
  const { t } = useTranslation('solutionSetup');
  const registry = defaultWidgetRegistry();
  const definition = useMemo(
    () => parseDashboardDefinition(JSON.parse(plan.dashboard.definition), { catalog: registry.catalog }),
    [plan.dashboard.definition, registry],
  );
  const bindings = useMemo(() => previewBindings(t('sampleDevice')), [t]);
  const hub = useMemo(
    () => new SyntheticDataSource({ onOff: recipe.metrics.filter((m) => m.dataType === 'BOOLEAN').map((m) => m.key) }),
    [recipe.metrics],
  );
  useEffect(() => () => hub.disposeAll(), [hub]);

  return (
    <div className="space-y-4">
      <SectionPanel title={t('willCreate')} description={t('willCreateHelp')}>
        <dl className="grid gap-x-4 gap-y-2 text-sm sm:grid-cols-[max-content_1fr]">
          <Item label={t('resProfile')} value={recipe.name} token={recipe.token} />
          <dt className="font-medium">{t('readings')}</dt>
          <dd>
            <ul role="list" className="space-y-1">
              {recipe.metrics.map((m) => (
                <li key={m.key}>
                  {m.name} <Token value={m.key} /> · {t(`type_${m.dataType}`)}{m.unit ? ` · ${m.unit}` : ''}
                </li>
              ))}
            </ul>
          </dd>
          <dt className="font-medium">{t('alarms')}</dt>
          <dd>
            {recipe.alarms.length === 0 ? t('noAlarms') : (
              <ul role="list" className="space-y-1">
                {recipe.alarms.map((a) => <li key={a.key}><AlarmSentence alarm={a} recipe={recipe} /></li>)}
              </ul>
            )}
          </dd>
          <Item label={t('resType')} value={recipe.name} token={recipe.token} />
          <Item label={t('resDashboard')} value={`${plan.dashboard.name} (${t(`layout_${recipe.dashboard}`)})`} token={plan.dashboard.token} />
        </dl>
        <Disclosure className="mt-3" summary={t('exactContent')}>
          <pre className="mt-2 max-h-80 overflow-auto rounded-md bg-muted p-3 text-xs">
            {JSON.stringify(JSON.parse(plan.deviceBundleJson), null, 2)}
          </pre>
          <pre className="mt-2 max-h-80 overflow-auto rounded-md bg-muted p-3 text-xs">
            {JSON.stringify(JSON.parse(plan.dashboard.definition), null, 2)}
          </pre>
        </Disclosure>
      </SectionPanel>

      {recipe.alarms.length > 0 && (
        <SectionPanel title={t('testsTitle')} description={t('testsHelp')}>
          <ul role="list" className="space-y-3 text-sm">
            {recipe.alarms.map((a) => (
              <li key={a.key}>
                <p className="font-medium">{a.name}</p>
                <ul role="list" className="space-y-1">
                  {checks.filter((c) => c.alarmKey === a.key).map((c, i) => (
                    <li key={i} className="flex items-start gap-2">
                      {c.passed
                        ? <CheckCircle2 role="img" aria-label={t('passed')} className="mt-0.5 size-4 shrink-0 text-success" />
                        : <XCircle role="img" aria-label={t('failed')} className="mt-0.5 size-4 shrink-0 text-destructive" />}
                      {t(`check_${c.expect}${c.seconds > 0 ? '_held' : ''}`, {
                        value: a.op === 'eq' ? t(c.value === 1 ? 'valueOn' : 'valueOff') : readingText(a, recipe, c.value),
                        duration: formatDuration(c.seconds),
                      })}
                    </li>
                  ))}
                </ul>
              </li>
            ))}
          </ul>
        </SectionPanel>
      )}

      <SectionPanel title={t('previewTitle')} description={t('previewHelp')}>
        {/* As tall as the board: it takes no input, so nothing in it could be scrolled into view. */}
        <div className="rounded-md border border-border p-2" inert>
          <DashboardRenderer definition={definition} hub={hub} registry={registry} bindings={bindings} seedHistory={false} />
        </div>
      </SectionPanel>
    </div>
  );
}

function Token({ value }: { value: string }) {
  return <code className="text-xs text-muted-foreground">{value}</code>;
}

function Item({ label, value, token }: { label: string; value: string; token: string }) {
  return (
    <>
      <dt className="font-medium">{label}</dt>
      <dd className="wrap-anywhere">{value} <Token value={token} /></dd>
    </>
  );
}

function readingText(alarm: Alarm, recipe: Recipe, value: number): string {
  const unit = recipe.metrics.find((m) => m.key === alarm.metric)?.unit;
  return unit ? `${formatExactNumber(value)}\u00a0${unit}` : formatExactNumber(value);
}

function AlarmSentence({ alarm, recipe }: { alarm: Alarm; recipe: Recipe }) {
  const { t } = useTranslation('solutionSetup');
  const condition = alarm.op === 'eq'
    ? t(alarm.threshold === 1 ? 'whenOn' : 'whenOff')
    : `${t(`when_${alarm.op}`)} ${readingText(alarm, recipe, alarm.threshold ?? 0)}`;
  return (
    <>
      {t(alarm.forSeconds ? 'alarmSentenceFor' : 'alarmSentence', {
        name: alarm.name,
        reading: recipe.metrics.find((m) => m.key === alarm.metric)?.name,
        condition,
        duration: formatDuration(alarm.forSeconds ?? 0),
        severity: t(`severity_${alarm.severity}`),
      })}
    </>
  );
}
