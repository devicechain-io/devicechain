// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Declare a group rollout: an AVAILABLE artifact, a device group, how many devices may be
// updating at once, and optionally the cohorts it moves through, the failures that pause it and when
// it may work.
//
// The rollout is created DRAFT and tells no device anything; the detail page starts it. That
// keeps the one irreversible-looking step (freezing the group and dispatching the first
// devices) behind a button the operator presses while looking at what it will do.

import { listAll } from '@/lib/api/list-all';
import { useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { isValidToken } from '@devicechain/client';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { IntegerInput } from '@/components/ui/integer-input';
import { Combobox, type ComboboxOption } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { HintText } from '@/components/ui/hint-text';
import { ErrorBanner } from '@/components/ui/error-banner';
import { useQuery } from '@/lib/hooks/use-query';
import { errMessage } from '@/routes/common';
import { listDeviceGroupTargets } from '@/lib/api/device-management';
import { listGroupMemberTokens } from '@/lib/api/browse';
import { createRollout, listArtifacts } from '@/lib/api/update-management';
import { CohortEditor } from './CohortEditor';
import { ScheduleEditor } from './ScheduleEditor';
import {
  addCohort,
  buildCohorts,
  buildSchedule,
  CanaryError,
  cohortProblems,
  MAX_RATE_MINUTES,
  MAX_RATE_SAMPLES,
  newSchedule,
  scheduleOk,
  type CohortDraft,
} from './rolloutPlan';
import '@/i18n/lazy/updates';

// The service's bounds, restated so a value it would refuse is refused before the round trip.
export const MAX_IN_FLIGHT = 1000;

function parseCount(raw: string): number | null {
  if (!/^\d+$/.test(raw.trim())) return null;
  const n = Number(raw.trim());
  return Number.isSafeInteger(n) ? n : null;
}

export function NewRolloutForm({ onCreated }: { onCreated: (token: string) => void }) {
  const { t } = useTranslation('updates');
  const [token, setToken] = useState('');
  const [name, setName] = useState('');
  const [artifactToken, setArtifactToken] = useState('');
  const [groupToken, setGroupToken] = useState('');
  const [maxInFlight, setMaxInFlight] = useState('10');
  const [threshold, setThreshold] = useState('');
  const [staged, setStaged] = useState(false);
  const [cohorts, setCohorts] = useState<CohortDraft[]>([]);
  const [rateOn, setRateOn] = useState(false);
  const [rate, setRate] = useState({ percentage: 10, minutes: 60, minimumSamples: 10 });
  const [schedule, setSchedule] = useState(newSchedule);
  const [startInvalid, setStartInvalid] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // A token is spent once: a double click must not send the create twice.
  const inFlight = useRef(false);

  const artifacts = useQuery(
    () => listAll(page => listArtifacts({ ...page, state: 'AVAILABLE' })).then((r) => r.results),
    [],
  );
  const groups = useQuery(() => listDeviceGroupTargets(), []);

  const artifactOptions: ComboboxOption[] = useMemo(
    () =>
      (artifacts.current ?? []).map((a) => ({
        value: a.token,
        label: `${a.name} ${a.version} (${a.component})`,
      })),
    [artifacts.current],
  );
  const groupOptions: ComboboxOption[] = useMemo(
    () => (groups.current ?? []).map((g) => ({ value: g.token, label: g.name ? `${g.name} (${g.token})` : g.token })),
    [groups.current],
  );

  const cap = parseCount(maxInFlight);
  const capOk = cap != null && cap >= 1 && cap <= MAX_IN_FLIGHT;
  const thresholdValue = threshold.trim() === '' ? undefined : parseCount(threshold);
  const thresholdOk = thresholdValue === undefined || (thresholdValue != null && thresholdValue >= 1);
  const tokenOk = isValidToken(token);
  const closingName = t('cohortClosingName');
  const cohortsOk = !staged || cohortProblems(cohorts, closingName).every((p) => !p);
  const rateOk =
    !rateOn ||
    (rate.percentage >= 1 && rate.percentage <= 99 && rate.minutes >= 1 && rate.minutes <= MAX_RATE_MINUTES &&
      rate.minimumSamples >= 1 && rate.minimumSamples <= MAX_RATE_SAMPLES);
  const ready = !!artifacts.current && !!groups.current && tokenOk && !!artifactToken && !!groupToken && capOk && thresholdOk && cohortsOk && rateOk &&
    !startInvalid && scheduleOk(schedule);

  const toggleStaged = (on: boolean) => {
    setStaged(on);
    if (on && cohorts.length === 0) setCohorts(addCohort([], 'percentage', (position) => t('cohortDefaultName', { position })));
  };

  const submit = async () => {
    if (!ready || inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setError(null);
    try {
      const created = await createRollout({
        token,
        name: name.trim() || undefined,
        artifactToken,
        groupToken,
        maxInFlight: cap!,
        failureThreshold: thresholdValue ?? undefined,
        cohorts: staged ? await buildCohorts(cohorts, closingName, groupToken, listGroupMemberTokens) : undefined,
        failureRate: rateOn
          ? { percentage: rate.percentage, windowSeconds: rate.minutes * 60, minimumSamples: rate.minimumSamples }
          : undefined,
        ...buildSchedule(schedule),
      });
      onCreated(created.token);
    } catch (err) {
      setError(err instanceof CanaryError ? t(err.key, err.values) : errMessage(err));
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  };

  return (
    <div className="space-y-4">
      <FormField label={t('rolloutFieldToken')} htmlFor="rollout-token">
        <Input id="rollout-token" value={token} onChange={(e) => setToken(e.target.value)} />
        {token && !tokenOk && <p className="mt-1 text-sm text-destructive">{t('tokenInvalid')}</p>}
      </FormField>
      <FormField label={t('rolloutFieldName')} htmlFor="rollout-name" description={t('rolloutFieldNameHelp')}>
        <Input id="rollout-name" value={name} onChange={(e) => setName(e.target.value)} />
      </FormField>
      <FormField label={t('rolloutFieldArtifact')} htmlFor="rollout-artifact" description={t('rolloutFieldArtifactHelp')}>
        <Combobox
          id="rollout-artifact"
          options={artifactOptions}
          value={artifactToken}
          onChange={setArtifactToken}
          placeholder={t('rolloutArtifactPlaceholder')}
          ariaLabel={t('rolloutFieldArtifact')}
        />
        {artifacts.error && <p className="mt-1 text-sm text-destructive">{artifacts.error}</p>}
      </FormField>
      <FormField label={t('rolloutFieldGroup')} htmlFor="rollout-group" description={t('rolloutFieldGroupHelp')}>
        <Combobox
          id="rollout-group"
          options={groupOptions}
          value={groupToken}
          onChange={setGroupToken}
          placeholder={t('rolloutGroupPlaceholder')}
          ariaLabel={t('rolloutFieldGroup')}
        />
        {groups.error && <p role="alert" className="mt-1 text-sm text-destructive">{groups.error}</p>}
      </FormField>
      <FormField label={t('rolloutFieldMaxInFlight')} htmlFor="rollout-cap" description={t('rolloutFieldMaxInFlightHelp')}>
        <Input id="rollout-cap" inputMode="numeric" value={maxInFlight} onChange={(e) => setMaxInFlight(e.target.value)} />
        {!capOk && <p className="mt-1 text-sm text-destructive">{t('rolloutMaxInFlightInvalid', { max: MAX_IN_FLIGHT })}</p>}
      </FormField>
      <FormField label={t('rolloutFieldThreshold')} htmlFor="rollout-threshold" description={t('rolloutFieldThresholdHelp')}>
        <Input id="rollout-threshold" inputMode="numeric" value={threshold} onChange={(e) => setThreshold(e.target.value)} />
        {!thresholdOk && <p className="mt-1 text-sm text-destructive">{t('rolloutThresholdInvalid')}</p>}
      </FormField>
      <div className="space-y-3">
        <label className="flex items-center gap-2 text-sm font-medium">
          <Checkbox checked={rateOn} onCheckedChange={(on) => setRateOn(on === true)} />
          {t('rolloutRateToggle')}
        </label>
        {rateOn && (
          <div className="grid items-end gap-3 sm:grid-cols-3">
            <FormField label={t('rolloutRatePercentage')} htmlFor="rollout-rate-percentage">
              <IntegerInput id="rollout-rate-percentage" value={rate.percentage} onChange={(percentage) => setRate({ ...rate, percentage })} />
            </FormField>
            <FormField label={t('rolloutRateMinutes')} htmlFor="rollout-rate-minutes">
              <IntegerInput id="rollout-rate-minutes" value={rate.minutes} onChange={(minutes) => setRate({ ...rate, minutes })} />
            </FormField>
            <FormField label={t('rolloutRateSamples')} htmlFor="rollout-rate-samples">
              <IntegerInput id="rollout-rate-samples" value={rate.minimumSamples} onChange={(minimumSamples) => setRate({ ...rate, minimumSamples })} />
            </FormField>
          </div>
        )}
        {!rateOk && (
          <p className="text-sm text-destructive">{t('rolloutRateInvalid', { minutes: MAX_RATE_MINUTES, samples: MAX_RATE_SAMPLES })}</p>
        )}
      </div>
      <div className="space-y-3">
        <label className="flex items-center gap-2 text-sm font-medium">
          <Checkbox checked={staged} onCheckedChange={(on) => toggleStaged(on === true)} />
          {t('rolloutStagedToggle')}
        </label>
        <HintText size="md">{t('rolloutStagedHelp')}</HintText>
        {staged && <CohortEditor cohorts={cohorts} groupOptions={groupOptions} onChange={setCohorts} />}
      </div>
      <ScheduleEditor schedule={schedule} onChange={setSchedule} onStartInvalid={setStartInvalid} />
      {error && <ErrorBanner message={error} onDismiss={() => setError(null)} />}
      <Button onClick={submit} loading={busy} disabled={!ready || busy}>
        {t('rolloutCreate')}
      </Button>
    </div>
  );
}
