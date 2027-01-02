// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import {
  DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow,
} from '@/components/ui/data-table';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FilePicker } from '@/components/ui/file-picker';
import { Notice } from '@/components/ui/notice';
import { Progress } from '@/components/ui/progress';
import { SectionPanel } from '@/components/ui/section-panel';
import { getArtifactFindings, getUpdateManagementInfo, type Artifact, type Findings } from '@/lib/api/update-management';
import { ArtifactUploadError, downloadParts, uploadSbom } from '@/lib/artifactUpload';
import { formatDateTime, formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { useUpdateAccess } from '@/lib/updateAuthority';
import { relativeTime } from '@/routes/devices/device-overview-data';
import '@/i18n/lazy/updates';

const rejection: ReadonlyMap<string, string> = new Map([
  ['snapshot revision did not advance', 'sbomOlder'],
  ['feed exceeds 20 MiB', 'sbomLargeFeed'],
  ['incomplete feed upload', 'sbomInterrupted'],
  ['lease expired', 'sbomInterrupted'],
  ['invalid advisory snapshot', 'sbomInvalidFeed'],
]);

export function SbomPanel({ artifact }: { artifact: Artifact }) {
  const { t, i18n } = useTranslation('updates');
  const { canWrite, canTrust } = useUpdateAccess();
  const [request, setRequest] = useState<{ page: number; snapshot?: string; changed?: boolean }>({ page: 1 });
  const { page, snapshot } = request;
  const query = useQuery(() => getArtifactFindings(artifact.token, page, snapshot), [artifact.token, request]);
  const result = query.current;
  const data = result === 'changed' ? undefined : result;
  const offered = !!query.data && query.data !== 'changed';
  const info = useQuery(async () => offered ? getUpdateManagementInfo() : null, [offered]);
  const store = info.current?.objectStoreConfigured;
  const [problem, setProblem] = useState<string>();
  const [progress, setProgress] = useState<number>();
  const active = useRef<AbortController | null>(null);
  const downloads = useRef<AbortController | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    downloads.current = controller;
    return () => {
      controller.abort();
      active.current?.abort();
    };
  }, []);

  const delay = useRef(1000);
  const { refetch } = query;
  useEffect(() => {
    if (result === 'changed') setRequest({ page: 1, changed: true });
    if (result === undefined) return;
    if (result === 'changed' || result?.status !== 'PENDING') {
      delay.current = 1000;
      return;
    }
    const timer = setTimeout(() => {
      delay.current = Math.min(delay.current * 2, 30000);
      refetch();
    }, delay.current);
    return () => clearTimeout(timer);
  }, [result, refetch]);

  if (result === null || (!offered && !query.error && !data)) return null;

  async function upload(file: File, parts: boolean) {
    if (!data || active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setProgress(0);
    setProblem(undefined);
    try {
      await uploadSbom(file, {
        signal: controller.signal,
        onProgress: (loaded, total) => setProgress(loaded / total),
      }, parts ? { token: artifact.token, revision: data.revision } : undefined);
    } catch (err) {
      const code = err instanceof ArtifactUploadError ? err.status : 0;
      if (!controller.signal.aborted) {
        if (code === 400) setProblem(parts ? t('sbomInvalidParts') : t('sbomInvalidFeed'));
        else if (code === 409 || code === 429) setProblem(t('sbomConflict'));
        else if (code === 401 || code === 403) setProblem(t('sbomDenied'));
        else if (code === 413) setProblem(parts ? t('sbomLargeParts') : t('sbomLargeFeed'));
        else setProblem(t('sbomFailed'));
      }
    } finally {
      active.current = null;
      setProgress(undefined);
      // Even a cancelled PUT may already have committed. Re-read both heads.
      setRequest({ page: 1 });
    }
  }

  const busy = progress !== undefined;
  const hasRevision = !!data?.revision;
  const compared = data?.status === 'COMPLETE' || data?.status === 'STALE';
  // Findings and revision history share one 100-row page in the served schema.
  const next = data && (data.moreHistory || page * 100 < data.exact + data.possible);
  return (
    <SectionPanel title={t('sbomTitle')} description={t('sbomPublisher')}
      action={<Button size="sm" variant="outline" disabled={busy} onClick={() => {
        setRequest({ page: 1 });
        info.refetch();
      }}>{t('common:reload')}</Button>}>
      <div className="space-y-3 text-sm wrap-anywhere">
        {request.changed && <p role="status">{t('sbomRestart')}</p>}
        {problem && <ErrorBanner message={problem} onDismiss={() => setProblem(undefined)} />}
        {query.error && <ErrorBanner message={t('sbomReadError')} />}
        {info.error && <ErrorBanner message={t('sbomStoreError')} />}
        {query.loading && <p role="status">{t('common:loading')}</p>}
        {busy && <>
          <Progress value={progress} aria-label={t('uploadProgressLabel')} />
          <Button variant="outline" onClick={() => active.current?.abort()}>{t('common:cancel')}</Button>
        </>}
        {data && <>
          {data.status !== 'COMPLETE' && <Notice role="status">{t(`sbom_${data.status}`, { defaultValue: t('sbomReadError') })}</Notice>}
          {store === false && <Notice>{t('sbomNoStore')}</Notice>}
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="min-w-0 space-y-2">
              <h3 className="font-semibold">{t('sbomParts')}</h3>
              <p>{t('sbomFormats')}</p>
              {canWrite && store && (artifact.state === 'AVAILABLE' || artifact.state === 'RETIRED') && data.snapshot &&
                <FilePicker accept=".json,application/json" disabled={busy} onPick={(file) => upload(file, true)}>
                  {hasRevision ? t('sbomReplace') : t('sbomAttach')}
                </FilePicker>}
              {hasRevision && <p>{t('sbomCoverage', { total: formatNumber(data.components), unknown: formatNumber(data.unidentified) })}</p>}
              {data.history.map((id) => (
                <div key={id}>
                  {id === data.revision && <strong>{t('sbomCurrent')} </strong>}
                  {store ? <Button variant="link" size="inline" className="max-w-full whitespace-normal text-start"
                    onClick={() => downloadParts(id, downloads.current?.signal).catch(() => setProblem(t('sbomDownloadError')))}>
                    {t('sbomDownload', { id })}
                  </Button> : id}
                </div>
              ))}
            </div>
            <div className="min-w-0 space-y-2">
              <h3 className="font-semibold">{t('sbomFeed')}</h3>
              <p>{t('sbomOwner')}</p>
              {canTrust && data.snapshot && <FilePicker accept=".json,application/json" disabled={busy} onPick={(file) => upload(file, false)}>
                {t('sbomImport')}
              </FilePicker>}
              {data.source && <p>{t('sbomSource')} {data.source}</p>}
              {data.feedTime && <p>{t('sbomActive')} {formatDateTime(data.feedTime)} ({relativeTime(data.feedTime, Date.now(), i18n.language)})</p>}
              {data.lastRejection && <p>{t('sbomRejected')} {t(rejection.get(data.lastRejection) ?? 'sbomInvalidFeed')}</p>}
            </div>
          </div>
          {compared && <Comparison data={data} />}
          {(page > 1 || next) && <div className="flex flex-wrap items-center gap-2">
            <Button variant="outline" size="sm" disabled={busy || page === 1}
              onClick={() => setRequest({ page: page - 1, snapshot: data.snapshot })}>{t('common:paginationPrev')}</Button>
            <span>{formatNumber(page)}</span>
            <Button variant="outline" size="sm" disabled={busy || !next}
              onClick={() => setRequest({ page: page + 1, snapshot: data.snapshot })}>{t('common:paginationNext')}</Button>
          </div>}
        </>}
      </div>
    </SectionPanel>
  );
}

function Comparison({ data }: { data: Findings }) {
  const { t } = useTranslation('updates');
  const headers = [t('sbomAdvisory'), t('sbomPackage'), t('sbomSeverity'), t('sbomFix'), t('sbomMatch')];
  return (
    <div className="space-y-2 border-t border-border pt-3">
      <p>{t('sbomCounts', { exact: formatNumber(data.exact), possible: formatNumber(data.possible) })}</p>
      {data.status === 'COMPLETE' && data.exact === 0 && data.possible === 0 && data.unidentified === 0 &&
        data.components > 0 && data.items.length === 0 && <p>{t('sbomEmpty')}</p>}
      {data.items.length > 0 && <DataTable className="[&_table]:table-fixed max-md:[&_table]:block max-md:[&_tbody]:block">
        <DataTableHead className="max-md:sr-only">
          {headers.map((name) => <DataTableHeaderCell key={name}>{name}</DataTableHeaderCell>)}
        </DataTableHead>
        <DataTableBody>
          {data.items.map((item) => (
            <DataTableRow key={`${item.advisory} ${item.package} ${item.affected}`} className="align-top max-md:block">
              {[item.advisory, item.package, item.severity, item.fix || '—',
                item.match === 'EXACT' ? t('sbomConfirmed') : t('sbomPossible')].map((value, index) => (
                <DataTableCell key={headers[index]} className="max-md:block">
                  <div className="font-semibold md:hidden">{headers[index]}</div>
                  <div>{value}</div>
                  {index === 1 && item.match !== 'EXACT' && <p>{t('sbomAffected')} {item.affected}</p>}
                </DataTableCell>
              ))}
            </DataTableRow>
          ))}
        </DataTableBody>
      </DataTable>}
    </div>
  );
}
