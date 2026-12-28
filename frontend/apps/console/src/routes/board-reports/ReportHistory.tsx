// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What became of a board report each time it was due, newest first, and who got it.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@/lib/hooks/use-query';
import { listBoardReportRuns } from '@/lib/api/board-reports';
import { formatTime } from '@/lib/utils';
import { Badge } from '@/components/ui/badge';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { EmptyState } from '@/components/ui/empty-state';
import { Pagination } from '@/components/ui/pagination';
import '@/i18n/lazy/boardReports';

const pageSize = 10;

const VARIANT: Record<string, 'success' | 'warning' | 'destructive'> = {
  SENT: 'success',
  PARTIAL: 'warning',
  UNKNOWN: 'warning',
  MISSED: 'destructive',
  FAILED: 'destructive',
};

export function ReportHistory({ token }: { token: string }) {
  const { t } = useTranslation('boardReports');
  const [pageNumber, setPageNumber] = useState(1);
  const { data, loading, error, refetch } = useQuery(
    () => listBoardReportRuns({ reportToken: token, pageNumber, pageSize }),
    [token, pageNumber],
  );
  // A newer service may answer a value this build has no words for: the value itself is shown.
  const statusText = (value: string) => t(`status_${value}`, { defaultValue: value });
  const reasonText = (value: string) => t(`reason_${value}`, { defaultValue: value });

  if (loading && !data) return <LoadingState description={t('common:loading')} />;
  if (error) return <ErrorState description={error} onRetry={refetch} />;
  if (!data || data.results.length === 0) return <EmptyState description={t('historyEmpty')} />;
  return (
    <>
      <ol className="space-y-4">
        {data.results.map((run) => (
          <li key={run.scheduledFor} className="rounded-md border p-3 text-sm">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-medium">{formatTime(run.scheduledFor)}</span>
              <Badge variant={VARIANT[run.status] ?? 'secondary'}>{statusText(run.status)}</Badge>
            </div>
            {run.reason && <p className="mt-1 text-muted-foreground">{reasonText(run.reason)}</p>}
            {run.nextAttemptAt && (
              <p className="mt-1 text-muted-foreground">{t('nextAttempt', { time: formatTime(run.nextAttemptAt) })}</p>
            )}
            <ul className="mt-2 space-y-1">
              {run.deliveries.map((delivery) => (
                <li key={delivery.email} className="flex flex-wrap justify-between gap-2">
                  <span data-shot-pii>{delivery.email}</span>
                  <span className="text-muted-foreground">
                    {statusText(delivery.status)}
                    {delivery.reason && delivery.reason !== run.reason && ` · ${reasonText(delivery.reason)}`}
                  </span>
                </li>
              ))}
            </ul>
          </li>
        ))}
      </ol>
      <Pagination
        pageNumber={pageNumber}
        pageSize={pageSize}
        pagination={data.pagination}
        onPageChange={setPageNumber}
        className="mt-4"
      />
    </>
  );
}
