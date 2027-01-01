// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// "Unlike its own past" (Preview), in the New detection rule drawer. The person picks a measured
// number, a window and a distance; the steps then fill in the two ORDINARY forms, the calculated
// metric and the detection rule, and each is saved by the person, who can change anything first.
// Nothing is saved behind their back, and there is no moment where one of the two exists without the
// screen saying so: after the first save the rule form stays open over a notice that names the saved
// metric, and a later visit offers that metric again.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { HintText } from '@/components/ui/hint-text';
import { Notice } from '@/components/ui/notice';
import { NumberField } from '@/components/ui/number-field';
import { SegmentedControl, type SegmentedOption } from '@/components/ui/segmented-control';
import { useToast } from '@/components/ui/toast';
import { listMetricDefinitions, type MetricDefinition } from '@/lib/api/device-management';
import { useQuery } from '@/lib/hooks/use-query';
import { MetricDefinitionForm } from './DefinitionForms';
import { DetectionRuleForm } from './DetectionRuleForm';
import { DEFAULT_WINDOW, WindowLengthFields, measuredNumbers, windowText } from './FormulaAverage';
import { buildUnusualReading } from './rule-presets';
import { distanceExpression, distanceMetricKey, readDistance, readDistanceFormula, unusualAlarmKey } from './unusual-reading';
import '@/i18n/lazy/deviceProfiles';

/** What the setup step decided. */
interface Plan {
  source: string;
  distance: number;
  // The distance metric: saved already, or still to be created with this pre-fill.
  metricKey: string;
  draft: { metricKey: string; name: string; unit: string; expression: string } | null;
  // Saved in this drawer, so the rule step can say so.
  created: boolean;
}

type Choice = 'saved' | 'new';
type Step = 'setup' | 'metric' | 'rule';
// Named outside the JSX so the literal-string lint reads them as data.
const STEP: Record<Step, Step> = { setup: 'setup', metric: 'metric', rule: 'rule' };
const TOAST_ERROR = 'error';

export function UnusualReading({ profileToken, onDone }: { profileToken: string; onDone: (message: string) => void }) {
  const { t } = useTranslation('deviceProfiles');
  const { toast } = useToast();
  const [plan, setPlan] = useState<Plan | null>(null);
  const [step, setStep] = useState<Step>(STEP.setup);
  // Read again for the rule step, so that its check knows the metric just created.
  const defs = useQuery(() => listMetricDefinitions(profileToken), [profileToken, step]);

  if (step === 'setup' || !plan) {
    return (
      <Setup
        metrics={defs.current}
        error={defs.error}
        onContinue={(next) => {
          setPlan(next);
          setStep(next.draft ? STEP.metric : STEP.rule);
        }}
      />
    );
  }

  if (step === 'metric' && plan.draft) {
    return (
      <div className="space-y-4" data-testid="unusual-metric-step">
        <Notice title={t('unusualStepMetricTitle')}>
          <p>{t('unusualStepMetric')}</p>
        </Notice>
        <Button type="button" size="sm" variant="outline" onClick={() => setStep(STEP.setup)}>
          {t('unusualBack')}
        </Button>
        <MetricDefinitionForm
          profileToken={profileToken}
          initial={plan.draft}
          onDone={(message, createdKey) => {
            if (!createdKey) return;
            toast(message);
            setPlan({ ...plan, metricKey: createdKey, draft: null, created: true });
            setStep(STEP.rule);
          }}
        />
      </div>
    );
  }

  const definition = buildUnusualReading(
    { metric: plan.metricKey, distance: plan.distance, alarmKey: unusualAlarmKey(plan.source) },
    { name: t('unusualRuleName', { metric: plan.source }), description: t('presetUnusualReadingDescription') },
  );
  return (
    <div className="space-y-4" data-testid="unusual-rule-step">
      <Notice title={t('unusualStepRuleTitle')} data-testid="unusual-saved">
        <p>{t(plan.created ? 'unusualMetricCreated' : 'unusualMetricUsed', { key: plan.metricKey })}</p>
        <p>{t('unusualStepRule', { preset: t('presetUnusualReadingName') })}</p>
      </Notice>
      {/* The form reads the definition once, so it waits for the metric's type to be known. */}
      {(defs.current || defs.error) && (
        <DetectionRuleForm
          profileToken={profileToken}
          profileMetrics={(defs.current ?? []).map((m) => ({ key: m.metricKey, dataType: m.dataType }))}
          initialDefinition={definition}
          // The form's own message is at its top, out of sight from the Create button.
          onSaveError={() => toast(t('unusualRuleFailed', { key: plan.metricKey }), TOAST_ERROR)}
          onDone={onDone}
        />
      )}
    </div>
  );
}

// Declared outside the JSX so the literal-string lint reads the values as data.
function choiceOptions(t: (key: string) => string): SegmentedOption<Choice>[] {
  return [
    { value: 'saved', label: t('unusualChoiceSaved') },
    { value: 'new', label: t('unusualChoiceNew') },
  ];
}

function Setup({
  metrics,
  error,
  onContinue,
}: {
  metrics: MetricDefinition[] | undefined;
  error: string | null;
  onContinue: (plan: Plan) => void;
}) {
  const { t } = useTranslation('deviceProfiles');
  const [chosen, setChosen] = useState<Choice | null>(null);
  const [saved, setSaved] = useState('');
  const [source, setSource] = useState('');
  const [span, setSpan] = useState(DEFAULT_WINDOW);
  const [distanceText, setDistanceText] = useState('');

  const all = metrics ?? [];
  // The distance metrics the profile already has, each with the metric and window it reads.
  const existing = all.flatMap((m) => {
    const reads = m.calculated && m.dataType === 'DOUBLE' && !m.historyOnly ? readDistanceFormula(m.expression) : null;
    return reads ? [{ key: m.metricKey, ...reads }] : [];
  });
  // With one saved already, start there: it is where a rule that was not saved goes on from.
  const choice: Choice = existing.length === 0 ? 'new' : (chosen ?? 'saved');
  const measured = measuredNumbers(all);
  const distance = readDistance(distanceText);
  const length = windowText(span);
  const picked = choice === 'saved' ? existing.find((m) => m.key === saved) : undefined;
  const from = choice === 'saved' ? picked?.source : source;
  const unit = all.find((m) => m.metricKey === from)?.unit;
  const ready = distance != null && (choice === 'saved' ? picked != null : length != null && measured.some((m) => m.metricKey === source));

  const proceed = () => {
    if (distance == null) return;
    if (choice === 'saved') {
      if (!picked) return;
      onContinue({ source: picked.source, distance, metricKey: picked.key, draft: null, created: false });
      return;
    }
    const metric = measured.find((m) => m.metricKey === source);
    if (!metric || !length) return;
    const key = distanceMetricKey(source, all.map((m) => m.metricKey));
    const draft = {
      metricKey: key,
      name: t('unusualMetricName', { metric: source }),
      // A distance is in the units of what it is measured from.
      unit: metric.unit ?? '',
      expression: distanceExpression(source, metric.dataType, length),
    };
    onContinue({ source, distance, metricKey: key, draft, created: false });
  };

  return (
    <div className="space-y-3 rounded-md border p-3" data-testid="unusual-setup">
      <p className="text-sm">{t('presetUnusualReadingHelp')}</p>
      {existing.length > 0 && (
        <SegmentedControl<Choice>
          ariaLabel={t('unusualChoiceLabel')}
          value={choice}
          onValueChange={setChosen}
          size="md"
          options={choiceOptions(t)}
        />
      )}
      {choice === 'saved' ? (
        <FormField label={t('unusualDistanceMetric')} htmlFor="unusual-saved-metric">
          <Combobox
            id="unusual-saved-metric"
            value={saved}
            onChange={setSaved}
            options={existing.map((m) => ({ value: m.key, description: t('unusualSavedReads', { metric: m.source, length: m.length }) }))}
            allowClear={false}
          />
        </FormField>
      ) : (
        <WindowLengthFields
          value={span}
          onChange={setSpan}
          leading={
            <FormField label={t('averageMetric')} htmlFor="unusual-source">
              <Combobox
                id="unusual-source"
                value={source}
                onChange={setSource}
                options={measured.map((m) => ({ value: m.metricKey }))}
                allowClear={false}
                emptyMessage={t('averageNoMetrics')}
              />
            </FormField>
          }
        />
      )}
      <FormField
        label={unit ? t('unusualDistanceUnit', { unit }) : t('unusualDistance')}
        htmlFor="unusual-distance"
        description={t('unusualDistanceHint')}
      >
        <NumberField emptyOnInvalid inputMode="decimal" min={0} id="unusual-distance" value={distanceText} onValueChange={setDistanceText} />
      </FormField>
      <HintText size="md">{t('unusualLimits')}</HintText>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <Button type="button" size="sm" disabled={!ready} onClick={proceed}>
        {t('unusualContinue')}
      </Button>
    </div>
  );
}
