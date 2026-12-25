// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import '@/i18n/lazy/alarmMaintenance';
import { useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Plus } from 'lucide-react';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { ListFilters } from '@/components/ui/list-filters';
import { PageShell } from '@/components/ui/page-shell';
import { Button } from '@/components/ui/button';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { EmptyState } from '@/components/ui/empty-state';
import { Pagination } from '@/components/ui/pagination';
import { RecordCell } from '@/components/ui/record-cell';
import { SegmentedControl } from '@/components/ui/segmented-control';
import { DataTable, DataTableHead, DataTableHeaderCell, DataTableBody, DataTableRow, DataTableCell } from '@/components/ui/data-table';
import { useQuery } from '@/lib/hooks/use-query';
import { formatTime } from '@/lib/utils';
import { listWindows, type MaintenanceWindow } from '@/lib/api/alarm-maintenance';

// The opening that matters now: the running or next one, or for a finished window its own times.
const opening = (w: MaintenanceWindow) =>
  w.openings?.[0] ?? (w.startTime && { start: w.startTime, end: w.endedAt ?? w.endTime });

export default function WindowsPage() {
  const { t } = useTranslation('alarmMaintenance');
  const navigate = useNavigate();
  const { claims } = useAuth();
  const read = hasAuthority(claims, 'alarm:read');
  const write = hasAuthority(claims, 'alarm:write');
  const [status, setStatus] = useState('ACTIVE');
  const [page, setPage] = useState(1);
  const query = useQuery(() => read ? listWindows({ pageNumber: page, pageSize: 25, status }) : Promise.resolve(null), [read, status, page], [read, status, page]);
  return (
    <PageShell
      title={t('title')}
      description={t('listDescription')}
      action={read && query.data && write ? <Button asChild><Link to="/alarm-maintenance/new"><Plus size={16} /> {t('new')}</Link></Button> : undefined}
    >
      {query.loading && !query.data ? <LoadingState /> : query.error && !query.data ? <ErrorState description={query.error} onRetry={query.refetch} /> : query.data ? <div className="space-y-4">
        <ListFilters values={[status !== 'ACTIVE']}>
          <SegmentedControl value={status} onValueChange={v => { setStatus(v); setPage(1); }} ariaLabel={t('status')}
            options={['SCHEDULED', 'ACTIVE', 'ENDED'].map(value => ({ value, label: t(`status${value}`) }))} />
        </ListFilters>
        {query.data.results.length ? (
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('name')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('when')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('reasonColumn')}</DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {query.data.results.map(w => {
                const to = `/alarm-maintenance/${encodeURIComponent(w.token)}`;
                const time = opening(w);
                return (
                  <DataTableRow key={w.token} onClick={() => navigate(to)}>
                    <DataTableCell><RecordCell record={w} to={to} /></DataTableCell>
                    <DataTableCell className="text-muted-foreground">
                      {time ? t('opening', { start: formatTime(time.start), end: formatTime(time.end) }) : '—'}
                    </DataTableCell>
                    <DataTableCell>{w.reason}</DataTableCell>
                  </DataTableRow>
                );
              })}
            </DataTableBody>
          </DataTable>
        ) : <EmptyState description={t(`empty${status}`)} />}
        <Pagination pageNumber={page} pageSize={25} pagination={query.data.pagination} onPageChange={setPage} />
      </div> : null}
    </PageShell>
  );
}
