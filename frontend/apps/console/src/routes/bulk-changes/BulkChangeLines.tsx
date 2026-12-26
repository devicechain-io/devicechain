// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
} from '@/components/ui/data-table';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { Pagination } from '@/components/ui/pagination';
import type { BulkChangeLinePosting } from '@/gql/bulk-changes/graphql';
import { listBulkChangeLines } from '@/lib/api/bulk-changes';
import { formatDateTime, formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';

const PAGE_SIZE = 20;
// The server's code for a firmware line whose device was replaced while the line was open or unsent.
const DEVICE_REPLACED = 'DEVICE_REPLACED';
const COLUMNS = ['ordinal', 'target', 'posting', 'settlement', 'lineDiagnostic'] as const;
// Only planned lines can await retry, and only a posted line recovered enough to apply the change.
const LINE_ERROR_LABEL: Partial<Record<BulkChangeLinePosting, 'lineCurrentError' | 'lineRecoveredError'>> = {
  PLANNED: 'lineCurrentError',
  POSTED: 'lineRecoveredError',
};

export function BulkChangeLines({ token, refresh, kind }: { token: string; refresh: number; kind: string }) {
  const { t } = useTranslation('bulkChanges');
  const [cursors, setCursors] = useState<number[]>([]);
  const afterOrdinal = cursors[cursors.length - 1];
  const { data, loading, error, refetch } = useQuery(
    () => listBulkChangeLines(token, { pageNumber: 1, pageSize: PAGE_SIZE, afterOrdinal }, kind),
    [refresh],
    [token, afterOrdinal, kind],
  );
  const results = data?.results ?? [];
  const first = results[0]?.ordinal ?? null;
  const last = results[results.length - 1]?.ordinal ?? null;
  const { pageEnd, totalRecords } = data?.pagination ?? {};
  const hasMore = !loading && !error && last != null && pageEnd != null && totalRecords != null && pageEnd < totalRecords;

  return (
    <section className="space-y-3" aria-label={t('lines')}>
      <h2 className="text-base font-semibold">{t('lines')}</h2>
      {error ? (
        <ErrorState description={t('linesError')} onRetry={refetch} />
      ) : loading && !data ? (
        <LoadingState description={t('loadingLines')} />
      ) : results.length ? (
        <DataTable className="overflow-x-auto">
          <DataTableHead>
            {COLUMNS.map((column) => (
              <DataTableHeaderCell key={column}>{t(column)}</DataTableHeaderCell>
            ))}
          </DataTableHead>
          <DataTableBody>
            {results.map((line) => (
              <DataTableRow key={line.ordinal}>
                <DataTableCell>{formatNumber(line.ordinal)}</DataTableCell>
                <DataTableCell>
                  {line.redacted ? t('redacted') : line.targetToken ?? t('noTarget')}
                </DataTableCell>
                <DataTableCell>{t(`posting_${line.posting}`)}</DataTableCell>
                <DataTableCell>
                  {line.code === DEVICE_REPLACED
                    ? t('lineDeviceReplaced')
                    : line.otaAttemptToken && line.code
                      ? (line.code === 'CANCELLED' ? t('posting_CANCELLED') : line.code)
                      : (line.settlement ? t(`settlement_${line.settlement}`) : t('noSettlement'))}
                </DataTableCell>
                <DataTableCell className="whitespace-normal break-words">
                  {line.code && !line.otaAttemptToken && <div className="font-mono">{line.code}</div>}
                  {line.detail && <div>{line.detail}</div>}
                  {line.otaAssignmentToken && <div className="font-mono">
                    {line.otaAssignmentToken} / {line.otaAttemptToken}
                  </div>}
                  {line.commandToken && <div>{t('commandToken')} · <code>{line.commandToken}</code></div>}
                  {line.lastErrorCode && (
                    <div>
                      <span>{t(LINE_ERROR_LABEL[line.posting] ?? 'lineLastError', { code: line.lastErrorCode })}</span>
                      {line.lastErrorAt && (
                        <> · <time dateTime={line.lastErrorAt}>{formatDateTime(line.lastErrorAt)}</time></>
                      )}
                    </div>
                  )}
                  {!line.code && !line.detail && !line.lastErrorCode && !line.otaAssignmentToken && !line.commandToken
                    && t('noDiagnostic')}
                </DataTableCell>
              </DataTableRow>
            ))}
          </DataTableBody>
        </DataTable>
      ) : (
        <EmptyState description={t('emptyLines')} />
      )}
      {(data || cursors.length > 0) && (
        <Pagination
          pageNumber={cursors.length + 1}
          pageSize={PAGE_SIZE}
          pagination={{ pageStart: first, pageEnd: last, totalRecords: null, hasMore }}
          onPageChange={(page) => {
            if (page <= cursors.length) setCursors(cursors.slice(0, -1));
            else if (hasMore && last != null) setCursors([...cursors, last]);
          }}
        />
      )}
    </section>
  );
}
