// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { Detail } from '@/components/ui/detail-list';
import { Notice } from '@/components/ui/notice';
import { SectionPanel } from '@/components/ui/section-panel';
import type { OutcomeRun } from '@/lib/api/outcome-runs';
import { formatDateTime } from '@/lib/format';
import { Facts, StageBadge } from './parts';
import { runState, stopKey } from './state';

/** What was offered to and run on the device, newest first, with why each ended. */
export function RunHistory({ runs, limited }: { runs: OutcomeRun[]; limited: boolean }) {
  const { t } = useTranslation('outcomeIntents');
  const at = (run: OutcomeRun) => Date.parse(run.startedAt ?? run.expiresAt);
  const rows = [...runs].sort((a, b) => at(b) - at(a));
  return <SectionPanel title={t('runs')} description={t('runsHelp')}>
    {limited && <Notice><p>{t('runsLimited')}</p></Notice>}
    {rows.length ? <ul className="divide-y divide-border">{rows.map(run => {
      const state = runState(run);
      return <li key={run.reviewDigest} className="space-y-3 py-4 first:pt-0 last:pb-0">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="font-medium">{t('version', { version: run.version })}</span><StageBadge stage={state} />
        </div>
        {state === 'stopped' && <p className="text-sm">{t(stopKey(run.stopCode))}{run.stopCode && <> <span className="font-mono text-xs text-muted-foreground">{run.stopCode}</span></>}</p>}
        {run.deliveryStatus && (run.deliveryStatus === 'APPLIED' ? <p className="text-sm">{t('delivery_APPLIED')}</p>
          : <Notice><p>{t(`delivery_${run.deliveryStatus}`)}</p></Notice>)}
        <Facts>
          {run.startedAt && <Detail label={t('started')}>{t('byAt', { name: run.startedBy ?? '—', when: formatDateTime(run.startedAt) })}</Detail>}
          {run.startedAt && !run.stoppedAt && <Detail label={t('confirmedUntil')}>{formatDateTime(run.confirmedUntil)}</Detail>}
          {run.stoppedAt && <Detail label={t('ended')}>{formatDateTime(run.stoppedAt)}</Detail>}
          <Detail label={t('approvalEnds')}>{formatDateTime(run.expiresAt)}</Detail>
          {run.startedAt && <Detail label={t('lastChange')}>{run.lastBulkChange
            ? <Link className="text-primary underline wrap-anywhere" to={`/bulk-changes/${encodeURIComponent(run.lastBulkChange)}`}>{run.lastBulkChange}</Link> : t(run.deliveryStatus ? 'changeGone' : 'noChange')}</Detail>}
        </Facts>
      </li>;
    })}</ul> : !limited && <p className="text-sm text-muted-foreground">{t('noRuns')}</p>}
  </SectionPanel>;
}
