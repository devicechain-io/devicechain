// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatTime } from '@/lib/utils';
import { formatDate } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { useDebouncedValue } from '@/lib/hooks/use-debounced-value';
import {
  listAdminAuditEvents,
  listTenantDeletions,
  listTenants,
  type AdminAuditEvent,
} from '@/lib/api/admin';
import { tenantFilterOptions } from './auditTenantOptions';
import { TenantName } from './tenants/TenantName';
import { isoTime, type CsvColumn } from '@/lib/csv';
import { ExportCsvButton } from '@/components/ExportCsvButton';
import { ListFilters } from '@/components/ui/list-filters';
import { PageShell } from '@/components/ui/page-shell';
import { Badge } from '@/components/ui/badge';
import { Input } from '@/components/ui/input';
import { Combobox } from '@/components/ui/combobox';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { EmptyState } from '@/components/ui/empty-state';
import { Pagination } from '@/components/ui/pagination';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
} from '@/components/ui/data-table';

const pageSize = 25;
const EXPORT_STEM = 'admin-audit';

// Wire enum → catalog key for the operation badge. An operation this map does not
// cover (should not occur) falls back to its raw value rather than a blank cell —
// see the render below.
const OPERATION_LABEL_KEY: Record<string, string> = {
  login: 'opLogin',
  login_failed: 'opLoginFailed',
  create: 'opCreate',
  delete: 'opDelete',
  refresh: 'opRefresh',
  update: 'opUpdate',
};

// Category filter options: `value` is the wire enum sent to the query and never
// localized; `labelKey` resolves through t() at render time.
const CATEGORY_OPTIONS = [
  { value: 'auth', labelKey: 'categoryAuth' },
  { value: 'mutation', labelKey: 'categoryMutation' },
];

// Wire enum → catalog key for the category badge, mirroring CATEGORY_OPTIONS.
const CATEGORY_LABEL_KEY: Record<string, string> = {
  auth: 'categoryAuth',
  mutation: 'categoryMutation',
};

// Operation → badge colour, covering both auth events and admin mutations:
// created/succeeded green, failed/removed red, refreshed/changed neutral.
function operationVariant(op: string): 'success' | 'destructive' | 'secondary' | 'outline' {
  switch (op) {
    case 'login':
    case 'create':
      return 'success';
    case 'login_failed':
    case 'delete':
      return 'destructive';
    case 'refresh':
    case 'update':
      return 'secondary';
    default:
      return 'outline';
  }
}

// The journal stores schema-qualified table names (e.g. "user-management.roles");
// show just the table, plus the affected row's captured label (e.g. its token)
// when present, else its pk. Auth events carry no table.
function target(row: AdminAuditEvent): string {
  if (!row.tableName) return '—';
  const dot = row.tableName.lastIndexOf('.');
  const table = dot >= 0 ? row.tableName.slice(dot + 1) : row.tableName;
  const id = row.entityLabel || (row.entityPk ? `#${row.entityPk}` : '');
  return id ? `${table} ${id}` : table;
}

export default function AdminAuditPage() {
  const { t } = useTranslation('adminAudit');
  const [pageNumber, setPageNumber] = useState(1);
  const [category, setCategory] = useState('');
  const [tenant, setTenant] = useState('');
  const [actorInput, setActorInput] = useState('');
  // Debounce the actor field so typing a name fires one query, not one per key.
  const actor = useDebouncedValue(actorInput.trim(), 300);

  // Tenants populate the tenant filter dropdown (this is the cross-tenant view).
  const { data: tenants } = useQuery(() => listTenants(), []);
  // A completed deletion's retained journal is filed under its own key, not the token, so the
  // live tenants alone can never reach it. A failed read leaves the live options in place.
  const { data: deletions } = useQuery(
    () => listTenantDeletions({ pageNumber: 1, pageSize: 1000, completed: true }),
    [],
  );
  const liveById = new Map(tenants?.map((tr) => [tr.token, tr.name]));
  const retainedByKey = new Map(deletions?.results.map((d) => [d.retainedAuditTenant, d]));
  const tenantOptions = tenantFilterOptions(
    tenants ?? [],
    deletions?.results ?? [],
    (token, completedAt) =>
      t('deletedTenantOption', { token, date: formatDate(completedAt) }),
  );

  // Reset to the first page whenever a filter changes.
  useEffect(() => setPageNumber(1), [category, tenant, actor]);

  const { data, loading, error, refetch } = useQuery(
    () =>
      listAdminAuditEvents({
        pageNumber,
        pageSize,
        category: category || undefined,
        tenant: tenant || undefined,
        actor: actor || undefined,
      }),
    [pageNumber, category, tenant, actor],
  );

  // Wire values for category/operation (stable for filtering in a spreadsheet); the table
  // and the affected row's label are separate columns rather than the list's joined text.
  const exportColumns: CsvColumn<AdminAuditEvent>[] = [
    { header: t('colTime'), value: (r) => isoTime(r.occurredTime) },
    { header: t('colCategory'), value: (r) => r.category },
    { header: t('colActor'), value: (r) => r.actor },
    { header: t('colOperation'), value: (r) => r.operation },
    { header: t('colTenant'), value: (r) => r.tenant },
    { header: t('colTable'), value: (r) => r.tableName },
    { header: t('colTarget'), value: (r) => r.entityLabel || (r.entityPk ? `#${r.entityPk}` : '') },
    { header: t('colRows'), value: (r) => r.rowsAffected },
  ];

  const results: AdminAuditEvent[] = data?.results ?? [];
  const categoryOptions = CATEGORY_OPTIONS.map((o) => ({ value: o.value, label: t(o.labelKey) }));

  return (
    <PageShell
      title={t('title')}
      description={t('description')}
      filters={
        <>
          <ListFilters values={[tenant, category]}>
            <Combobox
              className="h-9 w-56"
              placeholder={t('allTenantsPlaceholder')}
              ariaLabel={t('colTenant')}
              value={tenant}
              onChange={setTenant}
              options={tenantOptions}
            />
            <Combobox
              className="h-9 w-44"
              placeholder={t('allCategoriesPlaceholder')}
              ariaLabel={t('colCategory')}
              value={category}
              onChange={setCategory}
              options={categoryOptions}
            />
          </ListFilters>
          <Input
            className="h-9 w-48"
            placeholder={t('filterByActorPlaceholder')}
            data-shot="admin-audit-actor"
            value={actorInput}
            onChange={(e) => setActorInput(e.target.value)}
          />
        </>
      }
      action={
          <ExportCsvButton
            fileStem={EXPORT_STEM}
            columns={exportColumns}
            scopeKey={`${category}|${tenant}|${actor}`}
            fetchPage={(pageNumber, pageSize) =>
              listAdminAuditEvents({
                pageNumber,
                pageSize,
                category: category || undefined,
                tenant: tenant || undefined,
                actor: actor || undefined,
              })
            }
          />
      }
    >
      <div className="space-y-6">
        {loading ? (
          <LoadingState description={t('loadingAuditLog')} />
        ) : error ? (
          <ErrorState description={error} onRetry={refetch} />
        ) : results.length === 0 ? (
          <EmptyState description={t('noAuditRecordsMatch')} onClearFilters={category || tenant || actor ? () => { setCategory(''); setTenant(''); setActorInput(''); } : undefined} />
        ) : (
          <>
            <DataTable>
              <DataTableHead>
                <DataTableHeaderCell>{t('colTime')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('colCategory')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('colActor')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('colOperation')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('colTenant')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('colTarget')}</DataTableHeaderCell>
              </DataTableHead>
              <DataTableBody>
                {results.map((row) => {
                  const retained = row.tenant ? retainedByKey.get(row.tenant) : undefined;
                  return (
                    <DataTableRow key={row.id}>
                      <DataTableCell className="whitespace-nowrap text-muted-foreground">
                        {formatTime(row.occurredTime)}
                      </DataTableCell>
                      <DataTableCell>
                        <Badge variant={row.category === 'auth' ? 'secondary' : 'outline'}>
                          {CATEGORY_LABEL_KEY[row.category] ? t(CATEGORY_LABEL_KEY[row.category]) : row.category}
                        </Badge>
                      </DataTableCell>
                      <DataTableCell className="font-medium text-foreground">
                        {row.actor || '—'}
                      </DataTableCell>
                      <DataTableCell>
                        <Badge variant={operationVariant(row.operation)}>
                          {OPERATION_LABEL_KEY[row.operation] ? t(OPERATION_LABEL_KEY[row.operation]) : row.operation}
                        </Badge>
                      </DataTableCell>
                      <DataTableCell>
                        {retained ? (
                          <div>
                            <TenantName token={retained.token} />
                            <div className="whitespace-nowrap text-xs text-muted-foreground">{retained.epoch}</div>
                          </div>
                        ) : row.tenant ? (
                          <TenantName token={row.tenant} name={liveById.get(row.tenant)} />
                        ) : '—'}
                      </DataTableCell>
                      <DataTableCell className="text-foreground">{target(row)}</DataTableCell>
                    </DataTableRow>
                  );
                })}
              </DataTableBody>
            </DataTable>
            <Pagination
              pageNumber={pageNumber}
              pageSize={pageSize}
              pagination={data!.pagination}
              onPageChange={setPageNumber}
              className="mt-4"
            />
          </>
        )}
      </div>
    </PageShell>
  );
}
