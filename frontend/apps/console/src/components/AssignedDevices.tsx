// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  dataTableLinkedRow,
} from '@/components/ui/data-table';
import { Pagination } from '@/components/ui/pagination';
import { RecordCell } from '@/components/ui/record-cell';
import { getDeviceNames } from '@/lib/api/device-management';
import { useQuery } from '@/lib/hooks/use-query';
import { listAssignedDevices, type AssignmentTargetType } from '@/lib/api/relationships';
import '@/i18n/lazy/entities';

const pageSize = 50;

/** The devices assigned to an asset or a customer. The assignment carries only their IDs, so
 *  the names are read beside it, and a failed name read leaves the IDs. */
export function AssignedDevices({ type, token }: { type: AssignmentTargetType; token: string }) {
  const { t } = useTranslation(['common', 'entities']);
  const [pageNumber, setPageNumber] = useState(1);
  const { data, loading, error, refetch } = useQuery(async () => {
    const page = await listAssignedDevices(type, token, { pageNumber, pageSize });
    const tokens = page.results.map((edge) => edge.source.token);
    const named = tokens.length > 0 ? await getDeviceNames(tokens).catch(() => []) : [];
    const names = new Map(named.map((device) => [device.token, device.name]));
    return { devices: tokens.map((id) => ({ token: id, name: names.get(id) })), pagination: page.pagination };
  }, [type, token, pageNumber]);

  if (loading && !data) return <LoadingState description={t('loading')} />;
  if (error) return <ErrorState description={error} onRetry={refetch} />;
  if (!data?.devices.length) return <EmptyState description={t('entities:assignedDevicesEmpty')} />;
  return (
    <>
      <DataTable>
        <DataTableHead>
          <DataTableHeaderCell>{t('colName')}</DataTableHeaderCell>
        </DataTableHead>
        <DataTableBody>
          {data.devices.map((device) => (
            <DataTableRow key={device.token} {...dataTableLinkedRow}>
              <DataTableCell>
                <RecordCell record={device} to={`/devices/${encodeURIComponent(device.token)}`} />
              </DataTableCell>
            </DataTableRow>
          ))}
        </DataTableBody>
      </DataTable>
      <Pagination pageNumber={pageNumber} pageSize={pageSize} pagination={data.pagination} onPageChange={setPageNumber} className="mt-4" />
    </>
  );
}
