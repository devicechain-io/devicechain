// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useState } from 'react';
import { useLocation } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import type { BulkChangeReversalRequest, BulkChangeSafetyInput } from '@/gql/bulk-changes/graphql';
import {
  abortBulkChange, pauseBulkChange, previewBulkChangeResume, previewBulkChangeReversal,
  COMMANDS_KIND, OTA_KIND, resumeBulkChange, reverseBulkChange, startBulkChange, type BulkChange,
} from '@/lib/api/bulk-changes';
import { formatNumber } from '@/lib/format';
import { useExpired } from '@/lib/hooks/use-expired';
import { useChangeAction, useReviewCreatedChange } from './ChangeAction';
import { SafetyLimits, safetyFrom } from './SafetyLimits';

type Props = {
  change: BulkChange;
  refresh: () => void;
  action: ReturnType<typeof useChangeAction>;
};

export function StartReady({ change, refresh, action }: Props) {
  const { t } = useTranslation('bulkChanges');
  const { state } = useLocation();
  const [reviewed, setReviewed] = useState(false);
  const expired = useExpired(change.expiresAt);
  return <div className="space-y-3 text-sm">
    {(state?.planChanged || state?.contractChanged) && <p role="alert" className="font-medium text-destructive">
      {t(state.planChanged ? 'planChanged' : 'contractChanged')}
    </p>}
    <label className="flex items-center gap-2">
      <Checkbox checked={reviewed} onCheckedChange={value => setReviewed(value === true)} />
      {t('reviewed')}
    </label>
    <p className="text-muted-foreground">{t('startEffect', { count: change.targetCount })}</p>
    {expired && <p role="note">{t('startExpired')}</p>}
    <Button disabled={!reviewed || expired || action.busy}
      onClick={() => action.runControl(() => startBulkChange(change.token, change.contractDigest), refresh)}>{t('start')}</Button>
  </div>;
}

export function ChangeControls({ change, refresh, action, operate }: Props & { operate: boolean }) {
  const { t } = useTranslation('bulkChanges');
  const { token, dispatch } = change;
  const [aborting, setAborting] = useState(false);
  const canAbort = ['READY', 'RUNNING', 'PAUSED'].includes(dispatch);
  const ota = change.kind === OTA_KIND;
  // An ambiguous canary can still be resolved as confirmed and resumed; the server refuses resume until then.
  const canaryAmbiguous = ota && change.pauseReason === 'OTA_CANARY_AMBIGUOUS';
  const canaryFailed = ota && !canaryAmbiguous && change.pauseReason?.startsWith('OTA_CANARY_');
  const commands = change.kind === COMMANDS_KIND;
  const canReverse = !ota && !commands && operate && ['DISPATCHED', 'ABORTED'].includes(dispatch)
    && !change.reversalOf && change.pauseReason !== 'RETENTION_EXPIRED';

  if (!canAbort && !canReverse) return null;
  return <div className="space-y-3 rounded-md border p-4 text-sm">
    {canReverse && <Reversal change={change} action={action} />}
    {canAbort && <div className="flex flex-wrap items-center gap-3">
      {aborting ? <>
        <p className="w-full">{t(ota ? 'otaAbortWarning' : commands ? 'commandsAbortWarning' : 'abortWarning')}</p>
        <Button variant="destructive" disabled={action.busy}
          onClick={() => action.runControl(() => abortBulkChange(token), refresh)}>{t('confirmAbort')}</Button>
        <Button variant="outline" disabled={action.busy} onClick={() => setAborting(false)}>{t('common:cancel')}</Button>
      </> : <>
        {dispatch === 'RUNNING' && <Button disabled={action.busy}
          onClick={() => action.runControl(() => pauseBulkChange(token), refresh)}>{t('pause')}</Button>}
        <Button variant="outline" className="text-destructive" disabled={action.busy}
          onClick={() => { action.clear(); setAborting(true); }}>{t('abort')}</Button>
      </>}
    </div>}
    {dispatch === 'PAUSED' && canaryFailed && <p>{t('canaryFailed')}</p>}
    {dispatch === 'PAUSED' && canaryAmbiguous && <p>{t('canaryAmbiguous')}</p>}
    {dispatch === 'PAUSED' && !canaryFailed && operate && !aborting && <Resume change={change} refresh={refresh} action={action} />}
  </div>;
}

function Resume({ change, refresh, action }: Props) {
  const { t } = useTranslation('bulkChanges');
  const [review, setReview] = useState<{
    safety: BulkChangeSafetyInput;
    preview: Awaited<ReturnType<typeof previewBulkChangeResume>>;
  }>();
  const preview = review?.preview;
  return <form className="space-y-3 border-t pt-3" onSubmit={event => {
    event.preventDefault();
    if (review) return;
    const safety = safetyFrom(new FormData(event.currentTarget));
    void action.run(async () => setReview({ safety, preview: await previewBulkChangeResume(change.token, safety) }));
  }}>
    <fieldset disabled={action.busy || !!review}><SafetyLimits current={change.safety} /></fieldset>
    {!review || !preview ? <Button type="submit" disabled={action.busy}>{t('previewResume')}</Button> : <>
      <h3 className="font-semibold">{t('contract')}</h3>
      <p className="break-all font-mono">{preview.contractDigest}</p>
      <pre tabIndex={0} className="max-h-60 overflow-auto whitespace-pre-wrap break-all rounded bg-muted p-3 text-xs">{preview.contract}</pre>
      {!preview.withinContract && <p role="alert">{t('widened')}</p>}
      {preview.thresholdStillExceeded && <p role="alert">{t('exceeded')}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="button"
          disabled={action.busy || !preview.withinContract || preview.thresholdStillExceeded || !preview.contractDigest || !preview.contract}
          onClick={() => action.runControl(() => resumeBulkChange(change.token, review.safety, preview.contractDigest), refresh)}>
          {t('resume')}
        </Button>
        <Button type="button" variant="outline" disabled={action.busy}
          onClick={() => { action.clear(); setReview(undefined); }}>{t('common:back')}</Button>
      </div>
    </>}
  </form>;
}

const counts = ['reversibleCount', 'changedSinceCount', 'redactedCount', 'alreadyReversedCount', 'notPostedCount'] as const;

function Reversal({ change, action }: Omit<Props, 'refresh'>) {
  const { t } = useTranslation('bulkChanges');
  const [open, setOpen] = useState(false);
  const [override, setOverride] = useState(false);
  const [review, setReview] = useState<{
    request: BulkChangeReversalRequest;
    preview: Awaited<ReturnType<typeof previewBulkChangeReversal>>;
  }>();
  const reviewCreated = useReviewCreatedChange();
  if (!open) return <Button variant="outline" onClick={() => setOpen(true)}>{t('reverse')}</Button>;
  return <form className="space-y-4" onSubmit={event => {
    event.preventDefault();
    if (review) return;
    const data = new FormData(event.currentTarget);
    const request = {
      original: change.token, token: crypto.randomUUID(), name: String(data.get('name')).trim(),
      overrideChanged: override, safety: safetyFrom(data),
    };
    void action.run(async () => setReview({ request, preview: await previewBulkChangeReversal(request) }));
  }}>
    <h2 className="text-base font-semibold">{t('reverse')}</h2>
    <fieldset className="space-y-4" disabled={action.busy || !!review}>
      <FormField label={t('name')}>
        <Input name="name" required pattern={/.*\S.*/.source} defaultValue={t('reversalName', { name: change.name })} />
      </FormField>
      <SafetyLimits />
      <label className="flex items-center gap-2">
        <Checkbox checked={override} disabled={action.busy || !!review} onCheckedChange={v => setOverride(v === true)} />
        {t('override')}
      </label>
      <p className="text-muted-foreground">{t('overrideHelp')}</p>
    </fieldset>
    {review && <>
      <dl className="flex flex-wrap gap-4 rounded-md bg-muted p-3">
        {counts.map(key => <div key={key}>
          <dt className="text-muted-foreground">{t(key)}</dt><dd>{formatNumber(review.preview[key])}</dd>
        </div>)}
      </dl>
      <p>{t('createHelp')}</p>
    </>}
    <div className="flex flex-wrap gap-2">
      {review ? <Button type="button" disabled={action.busy || !review.preview.reversibleCount}
        onClick={() => action.run(async () => reviewCreated(await reverseBulkChange(review.request), review.preview))}>
        {t('createReversal')}
      </Button> : <Button type="submit" disabled={action.busy}>{t('previewReversal')}</Button>}
      <Button type="button" variant="outline" disabled={action.busy} onClick={() => {
        action.clear();
        if (review) setReview(undefined);
        else { setOverride(false); setOpen(false); }
      }}>{t(review ? 'common:back' : 'common:cancel')}</Button>
    </div>
  </form>;
}
