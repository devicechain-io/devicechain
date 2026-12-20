// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Button } from '../../../packages/widgets/src/controls/base';
import type { BoardFreshness, BoardRefresh } from '@devicechain/dashboards';
import type { createBoardExport } from '@devicechain/widget-sdk';
import { useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';

const EMPTY: BoardFreshness = { lastUpdated: null, stale: false, canRefresh: false };
const emptySnapshot = () => EMPTY;
const noSubscription = () => () => {};

export function BoardEvidence({ title, evidence, refresh, quiet = false, controls = true }: {
  title: string;
  evidence: ReturnType<typeof createBoardExport>;
  refresh: BoardRefresh | undefined;
  quiet?: boolean;
  controls?: boolean;
}) {
  const { t, i18n } = useTranslation('view');
  const { stale, lastUpdated, canRefresh } = useSyncExternalStore(
    refresh?.subscribe ?? noSubscription, refresh?.snapshot ?? emptySnapshot, emptySnapshot,
  );
  const [download, setDownload] = useState<'idle' | 'pending' | 'empty' | 'failed'>('idle');

  const save = async () => {
    setDownload('pending');
    try {
      const [snapshot, { downloadEvidence }] = await Promise.all([evidence.capture(title), import('./download-evidence')]);
      if (snapshot.files.length === 0) {
        setDownload('empty');
        return;
      }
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
          {t('boardLastUpdated', {
            time: new Intl.DateTimeFormat(i18n.language, { dateStyle: 'short', timeStyle: 'medium' }).format(lastUpdated),
          })}
        </time>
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
