// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Plus } from 'lucide-react';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { bulkAccess } from './access';
import { StartChange } from './StartChange';
import { Badge, badgeVariants } from '@/components/ui/badge';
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
import { ListFilters } from '@/components/ui/list-filters';
import { PageShell } from '@/components/ui/page-shell';
import { Pagination } from '@/components/ui/pagination';
import { Select, SelectItem } from '@/components/ui/select';
import { listBulkChanges } from '@/lib/api/bulk-changes';
import { formatDateTime, formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';

const PAGE_SIZE = 20;
const COLUMNS = ['name', 'kind', 'dispatch', 'evidence', 'targetCount', 'createdAt'] as const;
const PREVIEW_KINDS = ['facets.set', 'devices.setEnabled', 'groups.membership', 'commands.send'];
const FILTERS = [
  { field: 'dispatch', values: ['DRAFT', 'PLANNING', 'READY', 'RUNNING', 'PAUSED', 'DISPATCHED', 'ABORTED'] },
  { field: 'evidence', values: ['OPEN', 'CLOSED'] },
  { field: 'kind', values: ['config.set', ...PREVIEW_KINDS] },
] as const;

export default function BulkChangesPage() {
  const { t } = useTranslation('bulkChanges');
  const { claims } = useAuth();
  const [starting, setStarting] = useState(false);
  const operate = bulkAccess(claims).operate;
  const [criteria, setCriteria] = useState({ pageNumber: 1, dispatch: '', evidence: '', kind: '' });
  const { pageNumber, dispatch, evidence, kind } = criteria;
  const { data, loading, error, refetch } = useQuery(
    () => listBulkChanges({
      pageNumber,
      pageSize: PAGE_SIZE,
      dispatch: dispatch || undefined,
      evidence: evidence || undefined,
      kind: kind || undefined,
    }),
    [],
    [pageNumber, dispatch, evidence, kind],
  );

  if (operate && starting) {
    return <PageShell title={t('title')} banner="devices"><StartChange cancel={() => setStarting(false)} /></PageShell>;
  }
  return (
    <PageShell title={t('title')} description={t('listDescription')} banner="devices">
      <div className="space-y-4">
        {operate && <Button onClick={() => setStarting(true)}><Plus />{t('newChange')}</Button>}
        <ListFilters values={[criteria.dispatch, criteria.evidence, criteria.kind]}>
          <div className="grid gap-3 sm:grid-cols-3 sm:max-w-3xl">
            {FILTERS.map(({ field, values }) => (
              <Select
                key={field}
                value={criteria[field]}
                onChange={(value) => setCriteria({ ...criteria, [field]: value, pageNumber: 1 })}
                ariaLabel={t(field)}
              >
                <SelectItem value="">{t(`all_${field}`)}</SelectItem>
                {values.map((value) => {
                  const label = t(`${field}_${value}`);
                  const preview = field === 'kind' && PREVIEW_KINDS.includes(value);
                  return (
                    <SelectItem key={value} value={value} textValue={label}>
                      {label}
                      {preview && <> <span className={badgeVariants({ variant: 'secondary', className: 'ml-1' })}>
                        {t('kindPreview')}
                      </span></>}
                    </SelectItem>
                  );
                })}
              </Select>
            ))}
          </div>
        </ListFilters>
        {error ? (
          <ErrorState description={t('listError')} onRetry={refetch} />
        ) : loading ? (
          <LoadingState description={t('loadingList')} />
        ) : data?.results.length ? (
          <DataTable className="overflow-x-auto">
            <DataTableHead>
              {COLUMNS.map((column) => (
                <DataTableHeaderCell key={column}>{t(column)}</DataTableHeaderCell>
              ))}
            </DataTableHead>
            <DataTableBody>
              {data.results.map((change) => (
                <DataTableRow key={change.token}>
                  <DataTableCell>
                    <Link className="font-medium text-primary hover:underline" to={encodeURIComponent(change.token)}>
                      {change.name || change.token}
                    </Link>
                  </DataTableCell>
                  <DataTableCell>{t(`kind_${change.kind}`, { defaultValue: change.kind })}</DataTableCell>
                  <DataTableCell><Badge variant="secondary">{t(`dispatch_${change.dispatch}`)}</Badge></DataTableCell>
                  <DataTableCell><Badge variant="outline">{t(`evidence_${change.evidence}`)}</Badge></DataTableCell>
                  <DataTableCell>{formatNumber(change.targetCount)}</DataTableCell>
                  <DataTableCell>{formatDateTime(change.createdAt)}</DataTableCell>
                </DataTableRow>
              ))}
            </DataTableBody>
          </DataTable>
        ) : (
          <EmptyState description={t(dispatch || evidence || kind ? 'noMatches' : 'emptyList')} />
        )}
        {(data || pageNumber > 1) && (
          <Pagination
            pageNumber={pageNumber}
            pageSize={PAGE_SIZE}
            pagination={data?.pagination ?? { pageStart: null, pageEnd: null, totalRecords: null }}
            onPageChange={(next) => setCriteria({ ...criteria, pageNumber: next })}
          />
        )}
      </div>
    </PageShell>
  );
}
