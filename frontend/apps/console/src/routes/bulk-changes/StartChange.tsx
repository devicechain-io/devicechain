// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { AsyncCombobox } from '@/components/ui/async-combobox';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { NumberField } from '@/components/ui/number-field';
import { useAuth } from '@/auth/AuthProvider';
import { tenantSession } from '@/auth/tenantSession';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { Select, SelectItem } from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import type { BulkChangeCreateRequest } from '@/gql/bulk-changes/graphql';
import { availableHandoffKinds, COMMANDS_KIND, createBulkChange, OTA_KIND, planBulkChange } from '@/lib/api/bulk-changes';
import { useQuery } from '@/lib/hooks/use-query';
import { parseJsonObject } from '@/lib/utils';
import { bulkAccess } from './access';
import { CommandFields, useCommandFields } from './CommandFields';
import { ContractSummary } from './ContractSummary';
import { searchDevices } from '@/lib/api/pickers';
import { formatDuration, formatNumber } from '@/lib/format';
import { useChangeAction, useReviewCreatedChange } from './ChangeAction';
import { SafetyLimits, safetyFrom, limits } from './SafetyLimits';
import { valueTypeLabel, valueTypes } from './valueTypes';


const formTypes: string[] = [...valueTypes, 'unset'];

interface Review {
  request: BulkChangeCreateRequest;
  plan: Awaited<ReturnType<typeof planBulkChange>>;
}

function PlanReview({ request, plan }: Review) {
  const { t } = useTranslation('bulkChanges');
  const { configSet, safety, deviceTokens } = request;
  const contract = request.kind === COMMANDS_KIND ? { kind: request.kind, intent: request.commandsSend, safety }
    : plan.otaContract && parseJsonObject(plan.otaContract);
  return <>
    <div className="space-y-3 rounded-md bg-muted p-4">
      <p role="status" className="text-base font-semibold">{t('totals', {
        admitted: formatNumber(plan.admittedCount), refused: formatNumber(plan.refusedCount),
      })}</p>
      {plan.refusals.length > 0 && <>
        <h3 className="text-muted-foreground">{t('samples')}</h3>
        <ul className="max-h-40 overflow-auto break-all">
          {plan.refusals.map(row => <li key={row.ordinal}>
            {row.ordinal} · <code>{row.token}</code> · {t('reason_' + row.code, { defaultValue: row.code })}
          </li>)}
        </ul>
      </>}
    </div>
    <div className="grid gap-5 md:grid-cols-2">
      <section className="min-w-0 space-y-2">
        <h3 className="font-semibold">{t('targetCount')} · {formatNumber(deviceTokens.length)}</h3>
        <pre className="max-h-52 overflow-auto rounded-md border p-3 text-xs leading-5" tabIndex={0}>
          {deviceTokens.join('\n')}
        </pre>
      </section>
      {request.kind === OTA_KIND || request.kind === COMMANDS_KIND ? <section className="min-w-0 space-y-2">
        <h3 className="font-semibold">{request.name}</h3>
        {contract ? <ContractSummary contract={contract} devices={deviceTokens.length} />
          : <p role="alert">{t('contractUnavailable')}</p>}
      </section> : <section className="min-w-0 space-y-2 break-words">
        <h3 className="font-semibold">{request.name}</h3>
        <p>{configSet?.unset ? t('unset') : valueTypeLabel(t, String(configSet?.valueType))} · <code>{configSet?.key}</code></p>
        {!configSet?.unset && <pre tabIndex={0} className="max-h-32 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-3">
          {JSON.stringify(configSet?.value)}
        </pre>}
        <h3 className="pt-2 font-semibold">{t('limits')}</h3>
        <dl className="space-y-1">
          {limits.map(key => <div key={key} className="flex justify-between gap-2">
            <dt className="text-muted-foreground">{t(key)}</dt>
            <dd className="tabular-nums">{safety?.[key] == null ? t('unlimited') : key === 'settleDeadlineSeconds'
              ? `${formatNumber(safety[key])} (${formatDuration(safety[key])})` : formatNumber(safety[key])}</dd>
          </div>)}
        </dl>
      </section>}
    </div>
  </>;
}

export function StartChange({ cancel }: { cancel: () => void }) {
  const { t } = useTranslation('bulkChanges');
  const { run, busy, feedback, clear } = useChangeAction();
  const reviewCreated = useReviewCreatedChange();
  const { claims } = useAuth();
  const { otaOperate, commandOperate } = bulkAccess(claims);
  const { current: served } = useQuery(
    () => otaOperate || commandOperate ? availableHandoffKinds() : Promise.resolve([]),
    [], [tenantSession, otaOperate, commandOperate],
  );
  const offered = [OTA_KIND, COMMANDS_KIND].filter(k => served?.includes(k)
    && (k === OTA_KIND ? otaOperate : commandOperate));
  const [kind, setKind] = useState('config.set');
  const [canaryFirst, setCanaryFirst] = useState(false);
  const ota = kind === OTA_KIND;
  const commands = kind === COMMANDS_KIND;
  const unavailable = kind !== 'config.set' && !offered.includes(kind);
  const [tokens, setTokens] = useState('');
  const [valueType, setType] = useState('STRING');
  const [review, setReview] = useState<Review>();
  const entries = tokens.split(/\r?\n/).map(token => token.trim()).filter(Boolean);
  // Match the planner's first-occurrence order so refusal ordinals line up with the review.
  const deviceTokens = [...new Set(entries)];
  const tooMany = entries.length > 10000;
  const command = useCommandFields(commands ? deviceTokens[0] ?? '' : '');

  function preview(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (review || tooMany || !deviceTokens.length || unavailable) return;
    const commandsSend = commands ? command.read() : undefined;
    if (commands && !commandsSend) return;
    const data = new FormData(event.currentTarget);
    const key = String(data.get('key')).trim();
    const request = {
      name: String(data.get('name')).trim(),
      token: crypto.randomUUID(),
      kind,
      deviceTokens,
      ...(ota ? { otaAssign: {
        artifactToken: String(data.get('artifactToken')).trim(), maxInFlight: Number(data.get('maxInFlight')), canaryFirst,
      } } : commandsSend ? { commandsSend } : { configSet: valueType === 'unset' ? { key, unset: true } : { key, valueType, value: String(data.get('value')) } }),
      safety: safetyFrom(data),
    };
    void run(async () => setReview({ request, plan: await planBulkChange(request) }));
  }

  return <section className="space-y-5 rounded-lg border bg-card p-5 text-sm">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h2 className="text-lg font-semibold">{t(review ? 'reviewPlan' : 'newChange')}</h2>
      <Button variant="ghost" disabled={busy} onClick={cancel}>{t('common:cancel')}</Button>
    </div>
    <form hidden={!!review} onSubmit={preview} className="space-y-5">
      <fieldset disabled={busy || !!review} className="min-w-0 space-y-5">
        <div className="grid gap-5 lg:grid-cols-2">
          <div className="min-w-0 space-y-3">
            <h3 className="font-semibold">{t('targetCount')} · {formatNumber(deviceTokens.length)}</h3>
            <AsyncCombobox value="" search={searchDevices} ariaLabel={t('addDevice')}
              placeholder={t('addDevice')} disabled={busy}
              onChange={token => setTokens([...deviceTokens, token].join('\n'))} />
            <FormField label={t('tokens')} description={t('tokenHelp')}>
              <Textarea rows={6} required value={tokens} onChange={e => setTokens(e.target.value)} />
            </FormField>
            {tooMany && <p role="alert" className="text-destructive">{t('tooMany')}</p>}
          </div>
          <div className="min-w-0 space-y-3">
            {offered.length > 0 ? <FormField label={t('kind')}>
              <Select value={kind} onChange={setKind} disabled={busy || !!review}>
                <SelectItem value="config.set">{t('kind_config.set')}</SelectItem>
                {offered.map(k => <SelectItem key={k} value={k}>{t('kind_' + k)}</SelectItem>)}
              </Select>
            </FormField> : <h3 className="font-semibold">{t('kind_config.set')}</h3>}
            <FormField label={t('name')}><Input name="name" required pattern={/.*\S.*/.source} /></FormField>
            {ota ? <>
              <FormField label={t('artifactToken')}><Input name="artifactToken" required pattern={/.*\S.*/.source} /></FormField>
              <FormField label={t('maxInFlight')}><NumberField name="maxInFlight" min={1} max={1000} defaultValue={1} required /></FormField>
              <label className="flex items-center gap-2">
                <Checkbox checked={canaryFirst} onCheckedChange={value => setCanaryFirst(value === true)} />
                {t('canaryFirst')}
              </label>
            </> : commands ? <CommandFields fields={command} disabled={busy || !!review} /> : <div className="space-y-3">
              <div className="grid gap-3 sm:grid-cols-2">
                <FormField label={t('setting')}><Input name="key" required pattern={/.*\S.*/.source} /></FormField>
                <FormField label={t('valueType')}>
                  <Select value={valueType} onChange={setType} disabled={busy || !!review}>
                    {formTypes.map(type =>
                      <SelectItem key={type} value={type}>{type === 'unset' ? t('unset') : valueTypeLabel(t, type)}</SelectItem>)}
                  </Select>
                </FormField>
              </div>
              {valueType !== 'unset' && <FormField label={t('value')}>
                <Textarea name="value" rows={2} required={valueType !== 'STRING'} />
              </FormField>}
            </div>}
          </div>
        </div>
        <div className="border-t pt-4"><SafetyLimits /></div>
      </fieldset>
      {!review && <Button loading={busy} disabled={tooMany || !deviceTokens.length || (commands && command.unreadable)} type="submit">{t('plan')}</Button>}
    </form>
    {review && <div className="space-y-5">
      <PlanReview {...review} />
      <p>{t('createHelp')}</p>
      <div className="flex flex-wrap gap-2">
        <Button loading={busy} disabled={!review.plan.admittedCount || unavailable || (ota && !review.plan.otaContract)}
          onClick={() => run(async () => reviewCreated(await createBulkChange(review.request), review.plan))}>{t('create')}</Button>
        <Button variant="outline" disabled={busy} onClick={() => { clear(); setReview(undefined); }}>{t('common:back')}</Button>
      </div>
    </div>}
    {feedback}
  </section>;
}
