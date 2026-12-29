// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Fragment } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/components/ui/data-table';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { listVersions, type Building, type Session } from '@/lib/api/buildings';
import { formatDateTime } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/buildings';

export function PlanVersions({ building, session, busy, onTake }: { building: Building; session: Session; busy: boolean; onTake: (version: number) => void }) {
  const { t } = useTranslation('buildings');
  const { data, error, refetch } = useQuery(() => listVersions(building.token, session), [building.token, building.publishedVersion, session]);
  if (!data) return error ? <ErrorState description={error} onRetry={refetch} /> : <LoadingState />;
  if (data.length === 0) return <EmptyState description={t('noVersion')} />;
  // Newest first, and the newest is the live one: publishing always adds a version, and copying one changes only the draft.
  return (
    <DataTable>
      <DataTableHead>
        <DataTableHeaderCell>{t('versionColumn')}</DataTableHeaderCell>
        <DataTableHeaderCell>{t('published')}</DataTableHeaderCell>
        <DataTableHeaderCell>{null}</DataTableHeaderCell>
      </DataTableHead>
      <DataTableBody>
        {data.map(({ version, publishedAt, publishedBy }, row) => (
          <DataTableRow key={version}>
            <DataTableCell>{version} {row === 0 && <Badge>{t('isLive')}</Badge>}</DataTableCell>
            <DataTableCell>{formatDateTime(publishedAt)}<span className="block wrap-anywhere text-xs text-muted-foreground">{publishedBy.split(/(?<=@)/).map((part, i) => <Fragment key={i}>{i > 0 && <wbr />}{part}</Fragment>)}</span></DataTableCell>
            <DataTableCell><Button size="sm" variant="outline" disabled={busy} onClick={() => onTake(version)}>{t('takeVersion')}</Button></DataTableCell>
          </DataTableRow>
        ))}
      </DataTableBody>
    </DataTable>
  );
}
