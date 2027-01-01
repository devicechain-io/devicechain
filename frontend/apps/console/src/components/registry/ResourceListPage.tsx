// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus } from 'lucide-react';
import { useQuery } from '@/lib/hooks/use-query';
import { PageShell } from '@/components/ui/page-shell';
import { Button } from '@/components/ui/button';
import { QueryBoundary } from '@/components/ui/query-boundary';
import { EmptyState } from '@/components/ui/empty-state';
import { Pagination } from '@/components/ui/pagination';
import { useToast } from '@/components/ui/toast';
import { FormDrawer } from '@/components/registry/FormDrawer';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableLink,
  DataTableRow,
  dataTableLinkedRow,
} from '@/components/ui/data-table';
import { useAuth } from '@/auth/AuthProvider';
import { mayWrite } from '@/lib/scope';
import type { RegistryResource } from '@/components/registry/types';
import '@/i18n/lazy/entities';

const pageSize = 20;

// Generic paginated list for a registry resource: a "New" action that opens the
// create drawer, clickable rows that route to the detail page, and the resource's
// own columns.
export function ResourceListPage<T>({ resource }: { resource: RegistryResource<T> }) {
  const { t } = useTranslation(['entities', 'common']);
  // Resolve one of this family's noun-bearing strings by its fixed suffix.
  const e = (suffix: string) => t(`entities:${resource.i18nKey}${suffix}`);
  const { toast } = useToast();
  const [pageNumber, setPageNumber] = useState(1);
  const [creating, setCreating] = useState(false);
  const query = useQuery(
    () => resource.list({ pageNumber, pageSize }),
    [pageNumber, resource.basePath],
    [resource.basePath, pageNumber],
  );
  const { data, refetch: reload } = query;

  const results = data?.results ?? [];
  const { claims } = useAuth();
  const canCreate = (resource.createRequires ?? ['device:write']).every((authority) => mayWrite(claims, authority));

  return (
    <PageShell
      title={e('TitlePlural')}
      description={e('ListDescription')}
      banner={resource.banner}
      action={canCreate && (
        <Button onClick={() => setCreating(true)} data-shot="new-button">
          <Plus size={16} /> {e('New')}
        </Button>
      )}
    >
      <FormDrawer open={creating} onOpenChange={setCreating} title={e('New')} shot={`${resource.i18nKey}-new`}>
        {resource.renderForm(undefined, (m) => {
          toast(m);
          setCreating(false);
          reload();
        })}
      </FormDrawer>
      <QueryBoundary query={query}>
      {results.length === 0 ? (
        <EmptyState description={e('ListEmpty')} create={canCreate ? { label: e('New'), onClick: () => setCreating(true) } : undefined} />
      ) : data && (
        <>
          <DataTable>
            <DataTableHead>
              {resource.columns.map((c) => (
                <DataTableHeaderCell key={c.header}>{t(c.header)}</DataTableHeaderCell>
              ))}
            </DataTableHead>
            <DataTableBody>
              {results.map((item) => (
                <DataTableRow
                  key={resource.idOf(item)}
                  {...dataTableLinkedRow}
                >
                  {resource.columns.map((c, column) => (
                    <DataTableCell key={c.header} className={c.className}>
                      {column === 0 ? (
                        <DataTableLink to={`${resource.basePath}/${encodeURIComponent(resource.tokenOf(item))}`}>
                          {c.cell(item)}
                        </DataTableLink>
                      ) : (
                        c.cell(item)
                      )}
                    </DataTableCell>
                  ))}
                </DataTableRow>
              ))}
            </DataTableBody>
          </DataTable>
          <Pagination
            pageNumber={pageNumber}
            pageSize={pageSize}
            pagination={data.pagination}
            onPageChange={setPageNumber}
            className="mt-4"
          />
        </>
      )}
      </QueryBoundary>
    </PageShell>
  );
}
