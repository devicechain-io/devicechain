// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/parquet';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { GraphQLRequestError, isStaleWrite } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { canExportEvents } from '@/lib/parquetAccess';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { LoadingState } from '@/components/ui/loading-state';
import { PageShell } from '@/components/ui/page-shell';
import { SectionPanel } from '@/components/ui/section-panel';
import { SegmentedControl } from '@/components/ui/segmented-control';
import type { ParquetAction, ParquetSchedule } from '@/gql/event-management/graphql';
import { getParquetExport, saveDestination, setExport, testDestination, type ExportStatus } from '@/lib/api/parquet';
import { isAvailableAfterUpgrade } from '@/lib/api/rolling-upgrade';
import { formatDateTime, formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';

const targetFields = ['endpoint', 'region', 'bucket'] as const;

const runFields = ['readings', 'published', 'missing', 'rootKey'] as const;

export default function ParquetExportPage() {
  const { claims } = useAuth();
  const { t } = useTranslation('parquet');
  return canExportEvents(claims)
    ? <ExportSettings />
    : <p>{t('unavailable')}</p>;
}

function ExportSettings() {
  const { t } = useTranslation('parquet');
  const [pages, setPages] = useState<string[]>([]);
  const [gap, setGap] = useState<{ root: string; after?: string }>();
  const [message, setMessage] = useState('');
  const [busy, setBusy] = useState(false);
  const after = pages[pages.length - 1];
  const query = useQuery(() => getParquetExport(after, gap !== undefined, gap?.after), [after, gap]);
  const status = query.current;

  // A write can commit before the reply is lost. Only a fresh read enables the next decision.
  async function write(send: () => Promise<string>, success: string) {
    if (busy || !status?.available) return;
    setBusy(true);
    setMessage('');
    try {
      const result = await send();
      setMessage(['OK', 'OVERWRITE', 'MISMATCH', 'MISSING', 'FAILED'].includes(result)
        ? result : result ? success : 'changed');
    } catch (err) {
      const locked = err instanceof GraphQLRequestError && err.errors?.some(({ extensions: e }) =>
        e?.code === 'UNAVAILABLE' && e.reason === 'BUSY');
      if (isAvailableAfterUpgrade(err)) setMessage('common:availableAfterUpgrade');
      else if (locked) setMessage('busy');
      else setMessage(isStaleWrite(err) ? 'stale' : 'changed');
    } finally {
      setPages([]);
      setGap(undefined);
      query.refetch();
      setBusy(false);
    }
  }

  function page(next: string[]) {
    setPages(next);
    setGap(undefined);
    setMessage('');
  }

  return <PageShell title={t('title')}>
    <div className="max-w-3xl space-y-4">
      {message && <p role="status" className="rounded-md bg-muted p-3 text-sm">{t(message)}</p>}
      {query.error ? <ErrorState description={query.error} onRetry={query.refetch} />
        : !status ? <LoadingState />
        : status.available !== true ? <p>{t('unavailable')}</p>
        : <fieldset disabled={busy} className="min-w-0 space-y-4">
          <Delivery status={status} write={write} />
          <Destination status={status} write={write} />
          <History status={status} gaps={setGap} requested={gap?.root} back={pages.length ? () => page(pages.slice(0, -1)) : undefined}
            next={cursor => page([...pages, cursor])} />
        </fieldset>}
    </div>
  </PageShell>;
}

interface Controls {
  status: ExportStatus;
  write: (send: () => Promise<string>, success: string) => Promise<void>;
}

function Destination({ status: { expected, target, state }, write }: Controls) {
  const { t } = useTranslation('parquet');
  const [accessKeyId, setId] = useState('');
  const [secretAccessKey, setSecret] = useState('');
  const pinned = state !== 'NONE' && state !== 'CLOSED';
  return <SectionPanel title={t('destination')} description={target?.credentialConfigured ? t('configured') : t('enterBoth')}>
    <form autoComplete="off" className="space-y-4" onSubmit={event => {
      event.preventDefault();
      const data = new FormData(event.currentTarget);
      const credential = { accessKeyId, secretAccessKey };
      setId('');
      setSecret('');
      if (!accessKeyId || !secretAccessKey) return;
      const target = {
        endpoint: String(data.get('endpoint')), region: String(data.get('region')), bucket: String(data.get('bucket')),
      };
      void write(() => saveDestination({ expected, target, credential }), 'saved');
    }}>
      <div className="grid gap-4 sm:grid-cols-2">
        {targetFields.map(field =>
          <FormField key={field} label={t(field)}>
            <Input name={field} defaultValue={target?.[field]} required readOnly={pinned} />
          </FormField>)}
        <FormField label={t('accessKeyId')}>
          <Input autoComplete="off" value={accessKeyId} onChange={e => setId(e.target.value)} required />
        </FormField>
        <FormField label={t('secretAccessKey')}>
          <Input type="password" autoComplete="new-password" value={secretAccessKey} onChange={e => setSecret(e.target.value)} required />
        </FormField>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" disabled={!accessKeyId || !secretAccessKey}>{t('save')}</Button>
        {target?.credentialConfigured && <Button type="button" variant="outline"
          onClick={() => write(() => testDestination(expected), 'FAILED')}>{t('test')}</Button>}
      </div>
    </form>
  </SectionPanel>;
}

function Delivery({ status: { expected, state, target, schedule, holdReason }, write }: Controls) {
  const { t } = useTranslation('parquet');
  const confirm = useConfirm();
  const [cadence, setCadence] = useState<ParquetSchedule>('HOURLY');
  const start = state === 'NONE' || state === 'CLOSED';
  const held = state !== 'RESTORE_HOLD' && holdReason != null;
  const change = async (action: ParquetAction) => {
    if (action === 'STOP' || action === 'ABANDON') {
      const description = t(action === 'STOP' ? 'stopWarning' : 'abandonWarning');
      if (!await confirm({ title: t(action), description, confirmLabel: t(action) })) return;
    }
    await write(() => setExport({ expected, action, ...(action === 'ENABLE' && { schedule: cadence }) }), 'updated');
  };
  return <SectionPanel title={t(held ? 'RESTORE_HOLD' : state)} description={schedule ? t(schedule) : undefined}>
    <div className="flex flex-wrap items-center gap-3">
      {start && (target?.tested ? <>
        <SegmentedControl ariaLabel={t('schedule')} value={cadence} onValueChange={setCadence}
          options={[{ value: 'HOURLY', label: t('HOURLY') }, { value: 'DAILY', label: t('DAILY') }]} />
        <Button onClick={() => change('ENABLE')}>{t('ENABLE')}</Button>
      </> : <p>{t('testFirst')}</p>)}
      {held && <>
        <p>{t('held')}</p>
        <Button onClick={() => change('RESUME')}>{t('retry')}</Button>
      </>}
      {!held && state === 'ACTIVE' && <Button onClick={() => change('PAUSE')}>{t('PAUSE')}</Button>}
      {!held && state === 'PAUSED' && <Button onClick={() => change('RESUME')}>{t('RESUME')}</Button>}
      {!held && (state === 'ACTIVE' || state === 'PAUSED') &&
        <Button variant="outline" onClick={() => change('STOP')}>{t('STOP')}</Button>}
      {state === 'RESTORE_HOLD' && <p>{t('cannotGoOn')} {t('abandonWarning')}</p>}
      {(held || state === 'RESTORE_HOLD') &&
        <Button variant="destructive" onClick={() => change('ABANDON')}>{t('ABANDON')}</Button>}
    </div>
  </SectionPanel>;
}

function History({ status, back, next, gaps, requested }: {
  status: ExportStatus;
  back?: () => void;
  next: (cursor: string) => void;
  requested?: string;
  gaps: (page: { root: string; after?: string }) => void;
}) {
  const { t } = useTranslation('parquet');
  const { nodes: [run], nextCursor } = status.runs;
  // A new publication can displace the first run between the list and the gap request.
  const details = requested === run?.rootKey ? run?.gaps : undefined;
  const more = details?.nextCursor;
  const root = run?.rootKey;
  return <SectionPanel title={t('history')}>
    {run?.state === 'PUBLISHED' ? <div className="space-y-3">
      <p>{formatDateTime(run.finishedAt ?? run.cycle)}</p>
      <dl className="grid grid-cols-2 gap-2 sm:grid-cols-4">
        {runFields.map(key =>
          <div key={key} className={key === 'rootKey' ? 'col-span-full' : undefined}><dt className="text-sm text-muted-foreground">{t(key)}</dt>
            <dd className="wrap-anywhere">{key === 'rootKey' ? run.rootKey : formatNumber(run[key])}</dd></div>)}
      </dl>
      {requested && requested !== root && <p role="status">{t('changed')}</p>}
      {root && run.missing > 0 && !details && <Button variant="outline" onClick={() => gaps({ root })}>{t('gaps')}</Button>}
      {details?.nodes.map((g, i) => <p key={i}>{t('gap', { from: formatDateTime(g.earliest),
        to: formatDateTime(g.latest), total: formatNumber(g.expected), missing: formatNumber(g.missing) })}</p>)}
      {root && more && <Button variant="outline" onClick={() => gaps({ root, after: more })}>{t('moreGaps')}</Button>}
    </div> : <p>{t(run ? 'unpublished' : 'empty')}</p>}
    <div className="mt-3 flex gap-2">
      {back && <Button variant="outline" onClick={back}>{t('previous')}</Button>}
      {nextCursor && <Button variant="outline" onClick={() => next(nextCursor)}>{t('next')}</Button>}
    </div>
  </SectionPanel>;
}
