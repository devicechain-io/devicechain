// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus } from 'lucide-react';
import { hasAuthority, isScoped, type DecodedClaims } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { FormDrawer } from '@/components/registry';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/components/ui/data-table';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { PageShell } from '@/components/ui/page-shell';
import { Pagination } from '@/components/ui/pagination';
import { RecordCell } from '@/components/ui/record-cell';
import { listBuildings, thisSession } from '@/lib/api/buildings';
import { useQuery } from '@/lib/hooks/use-query';
import { formatTime } from '@/lib/utils';
import '@/i18n/lazy/buildings';
import { CreateBuilding } from './CreateBuilding';

const PAGE_SIZE = 25;

/** The server refuses anyone else the list and the whole plan. A member limited to some customers opens a building by its address (CustomerBuilding). */
export const mayReadBuildings = (claims: DecodedClaims | null) => hasAuthority(claims, 'device:read') && !isScoped(claims);

export const mayEditBuildings = (claims: DecodedClaims | null) => mayReadBuildings(claims) && hasAuthority(claims, 'device:write');

export default function BuildingsPage() {
  const { t } = useTranslation('buildings');
  const { claims } = useAuth();
  const session = useTenantSession();
  if (mayReadBuildings(claims)) return <Buildings key={session} mayEdit={mayEditBuildings(claims)} />;
  return <Page><EmptyState description={t('notAllowed')} /></Page>;
}

function Page({ action, children }: { action?: ReactNode; children: ReactNode }) {
  const { t } = useTranslation('buildings');
  return (
    <PageShell title={t('title')} titleAdornment={<Badge variant="secondary">{t('preview')}</Badge>} description={t('intro')} banner="areas" action={action}>
      {children}
    </PageShell>
  );
}

function Buildings({ mayEdit }: { mayEdit: boolean }) {
  const { t } = useTranslation('buildings');
  const [session] = useState(thisSession);
  const [creating, setCreating] = useState(false);
  const [pageNumber, setPageNumber] = useState(1);
  const { data, error, refetch } = useQuery(() => listBuildings({ pageNumber, pageSize: PAGE_SIZE }, session), [pageNumber, session]);
  if (typeof data === 'string') return <Page><EmptyState description={t(data)} /></Page>;
  return (
    <Page action={data && mayEdit && <Button onClick={() => setCreating(true)}><Plus />{t('create')}</Button>}>
      {!data ? (error ? <ErrorState description={error} onRetry={refetch} /> : <LoadingState />)
        : data.results.length === 0 && pageNumber === 1 ? <EmptyState description={t('empty')} />
          : <List data={data} pageNumber={pageNumber} onPageChange={setPageNumber} />}
      <FormDrawer open={creating} onOpenChange={setCreating} title={t('create')} description={t('createText')}><CreateBuilding /></FormDrawer>
    </Page>
  );
}

type Found = Exclude<Awaited<ReturnType<typeof listBuildings>>, string>;

function List({ data, pageNumber, onPageChange }: { data: Found; pageNumber: number; onPageChange: (pageNumber: number) => void }) {
  const { t } = useTranslation('buildings');
  return (
    <div className="space-y-3">
      <DataTable>
        <DataTableHead>
          <DataTableHeaderCell>{t('name')}</DataTableHeaderCell>
          <DataTableHeaderCell>{t('live')}</DataTableHeaderCell>
          <DataTableHeaderCell>{t('changed')}</DataTableHeaderCell>
        </DataTableHead>
        <DataTableBody>
          {data.results.map((building) => (
            <DataTableRow key={building.token}>
              <DataTableCell><RecordCell record={building} to={`/buildings/${encodeURIComponent(building.token)}`} /></DataTableCell>
              <DataTableCell>
                {building.publishedVersion === null
                  ? <Badge variant="outline">{t('notPublished')}</Badge>
                  : t('version', { version: building.publishedVersion })}
              </DataTableCell>
              <DataTableCell>{formatTime(building.updatedAt)}</DataTableCell>
            </DataTableRow>
          ))}
        </DataTableBody>
      </DataTable>
      <Pagination pageNumber={pageNumber} pageSize={PAGE_SIZE} pagination={data.pagination} onPageChange={onPageChange} />
    </div>
  );
}
