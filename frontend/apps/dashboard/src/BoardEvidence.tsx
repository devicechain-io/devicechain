// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Button } from '../../../packages/widgets/src/controls/base';
import type { BoardFreshness, BoardRefresh } from '@devicechain/dashboards';
import type { createBoardExport } from '@devicechain/widget-sdk';
import { useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { captureEvidenceContext, type EvidenceView } from './evidence-context';

const EMPTY: BoardFreshness = { lastUpdated: null, stale: false, canRefresh: false };
const emptySnapshot = () => EMPTY;
const noSubscription = () => () => {};

export function BoardEvidence({ title, evidence, refresh, view, quiet = false, controls = true }: {
  title: string;
  evidence: ReturnType<typeof createBoardExport>;
  refresh: BoardRefresh | undefined;
  view?: EvidenceView;
  quiet?: boolean;
  controls?: boolean;
}) {
  const { t, i18n } = useTranslation('view');
  const freshness = useSyncExternalStore(
    refresh?.subscribe ?? noSubscription, refresh?.snapshot ?? emptySnapshot, emptySnapshot,
  );
  const { stale, lastUpdated, canRefresh } = freshness;
  const [download, setDownload] = useState<'idle' | 'pending' | 'empty' | 'failed'>('idle');

  const save = async () => {
    setDownload('pending');
    try {
      const context = view && captureEvidenceContext(title, view, freshness, Date.now());
      const [snapshot, { downloadEvidence }] = await Promise.all([evidence.capture(title), import('./download-evidence')]);
      if (snapshot.files.length === 0) {
        setDownload('empty');
        return;
      }
      if (context) snapshot.files.push({ name: 'board-context.json', data: JSON.stringify(context, null, 2) + '\n' });
      await downloadEvidence(snapshot);
      setDownload('idle');
    } catch (error) {
      console.error('Board download failed', error);
      setDownload('failed');
    }
  };

  return (
    <>
      {stale && <span className="board-evidence-stale" role="alert">{t('boardStale')}</span>}
      {lastUpdated !== null && (!quiet || stale) && (
        <time dateTime={new Date(lastUpdated).toISOString()} className="board-evidence-time">
          {t(view ? 'boardMostRecentUpdate' : 'boardLastUpdated', {
            time: new Intl.DateTimeFormat(i18n.language, { dateStyle: 'short', timeStyle: 'medium' }).format(lastUpdated),
          })}
        </time>
      )}
      {view && controls && canRefresh && lastUpdated === null && !stale && (
        <span className="board-evidence-time" role="status">{t('boardNoUpdate')}</span>
      )}
      {controls && canRefresh && (
        <Button type="button" className="board-evidence-control" onClick={() => refresh?.refresh()}>{t('boardRefresh')}</Button>
      )}
      {controls && (
        <Button type="button" className="board-evidence-control" disabled={download === 'pending'} onClick={() => void save()}>
          {download === 'pending' ? t('boardDownloading') : t('boardDownload')}
        </Button>
      )}
      {download === 'failed' && <span className="board-evidence-stale" role="alert">{t('boardDownloadFailed')}</span>}
      {download === 'empty' && <span className="board-evidence-time" role="status">{t('boardDownloadEmpty')}</span>}
    </>
  );
}
