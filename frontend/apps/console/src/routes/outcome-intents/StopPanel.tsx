// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { SectionPanel } from '@/components/ui/section-panel';
import { listOutcomeStopTargets, stopOutcomeExecution, type OutcomeRun, type OutcomeStopTarget } from '@/lib/api/outcome-runs';
import { useQuery } from '@/lib/hooks/use-query';
import { outcomeError } from './action';
import { StageBadge } from './parts';
import { isOpen, runState } from './state';

/**
 * Everything started and not yet closed, each with its Stop. It asks the device service only, so it works
 * without the automation service, with acting switched off, and after a run's permission has run out.
 * `runs` adds what the reader already knows is open, in case the list of targets does not answer.
 */
export function StopPanel({ token, runs = [], version, linked, onStopped }: {
  token?: string; runs?: OutcomeRun[]; version: number; linked: boolean; onStopped: () => void;
}) {
  const { t } = useTranslation('outcomeIntents');
  const confirm = useConfirm();
  const [busy, setBusy] = useState('');
  const [stopped, setStopped] = useState<string[]>([]);
  const [failure, setFailure] = useState('');
  const { data, error, loading, refetch } = useQuery(listOutcomeStopTargets, [version]);
  const targets = new Map<string, OutcomeStopTarget>();
  // What was last read stays on offer when a later read fails: stopping twice is harmless, a missing Stop is not.
  for (const target of [...data?.rows ?? [], ...runs.filter(isOpen)]) {
    if ((!token || target.token === token) && !stopped.includes(target.reviewDigest)) targets.set(target.reviewDigest, target);
  }
  const stop = async (target: OutcomeStopTarget) => {
    const name = t('versioned', { id: target.token, version: target.version });
    if (busy || !(await confirm({ title: t('stopTitle', { name }), description: t('stopConfirm'), confirmLabel: t('stop') }))) return;
    setBusy(target.reviewDigest); setFailure('');
    try {
      if (!(await stopOutcomeExecution(target.reviewDigest))) throw new Error(t('stopNoAnswer'));
      setStopped(list => [...list, target.reviewDigest]);
      onStopped();
    } catch (err) { setFailure(t('stopFailed', { name, reason: outcomeError(t, err) })); } finally { setBusy(''); }
  };
  // On one intent's page the panel is there only when it has something to say.
  if (token && !targets.size && !error && !failure && !stopped.length) return null;
  return <SectionPanel title={t('stopPanel')} description={t('stopPanelHelp')}>
    <div className="space-y-3">
      {error && <ErrorState description={t('stopListFailed', { reason: error })} onRetry={refetch} />}
      {failure && <ErrorBanner message={failure} />}
      {stopped.length > 0 && <Notice role="status" title={t('stoppedTitle')}><p>{t('stoppedNow')}</p></Notice>}
      {data?.limited && <Notice><p>{t('stopLimited')}</p></Notice>}
      {targets.size > 0 ? <ul className="divide-y divide-border rounded-md border border-border">{[...targets.values()].map(target => {
        const run = runs.find(r => r.reviewDigest === target.reviewDigest);
        const name = t('versioned', { id: target.token, version: target.version });
        return <li key={target.reviewDigest} className="flex flex-wrap items-center justify-between gap-3 p-3 text-sm">
          <span className="flex min-w-0 flex-wrap items-center gap-2 wrap-anywhere">
            {linked && !token ? <Link className="font-medium text-primary underline" to={`/outcome-intents/${encodeURIComponent(target.token)}?version=${target.version}`}>{name}</Link>
              : <span className="font-medium">{name}</span>}
            {run && <StageBadge stage={runState(run)} />}
          </span>
          <Button variant="destructive" disabled={!!busy} aria-label={t('stopNamed', { name })} onClick={() => void stop(target)}>{t('stop')}</Button>
        </li>;
      })}</ul> : !error && (loading && !data ? <LoadingState description={t('stopLoading')} /> : !stopped.length && <p className="text-sm text-muted-foreground">{t('stopNone')}</p>)}
    </div>
  </SectionPanel>;
}
