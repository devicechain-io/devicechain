// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The edge agents list: each gateway device with what its agent last said about itself, refreshed
// while the page is open. The agent is updated from the gateway device's Updates tab.

import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@/lib/hooks/use-query';
import { listEdgeAgents, type EdgeAgent } from '@/lib/api/edge-agents';
import { formatBytes } from '@/lib/artifactUpload';
import { formatTime } from '@/lib/utils';
import { useReload } from '@/routes/common';
import { Badge } from '@/components/ui/badge';
import { PageShell } from '@/components/ui/page-shell';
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
  DataTableLink,
  dataTableLinkedRow,
  DataTableRow,
} from '@/components/ui/data-table';
import '@/i18n/lazy/edgeAgents';

const pageSize = 20;
const refreshEvery = 30_000;

function StatusBadge({ agent }: { agent: EdgeAgent }) {
  const { t } = useTranslation('edgeAgents');
  if (!agent.gateway.enabled) return <Badge variant="warning">{t('disabled')}</Badge>;
  if (!agent.status) return <Badge variant="secondary" tooltip={t('notReportedHint')}>{t('notReported')}</Badge>;
  if (agent.status.overdue) return <Badge variant="destructive" tooltip={t('overdueHint')}>{t('overdue')}</Badge>;
  return <Badge variant="success">{t('reporting')}</Badge>;
}

function Backlog({ status }: { status: NonNullable<EdgeAgent['status']> }) {
  const { t, i18n } = useTranslation('edgeAgents');
  const number = (n: number) => n.toLocaleString(i18n.language);
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      {status.backlogEvents > 0
        ? t('backlogValue', { events: number(status.backlogEvents), size: formatBytes(status.backlogBytes) })
        : t('backlogEmpty')}
      {status.droppedEvents > 0 && (
        <Badge variant="warning" tooltip={t('droppedHint')}>
          {t('dropped', { number: number(status.droppedEvents) })}
        </Badge>
      )}
    </span>
  );
}

export default function EdgeAgentsPage() {
  const { t } = useTranslation('edgeAgents');
  const [pageNumber, setPageNumber] = useState(1);
  const [version, reload] = useReload();
  useEffect(() => {
    const timer = setInterval(reload, refreshEvery);
    return () => clearInterval(timer);
  }, [reload]);
  const { data, loading, error } = useQuery(() => listEdgeAgents({ pageNumber, pageSize }), [pageNumber, version]);
  const results = data?.results ?? [];

  return (
    <PageShell title={t('title')} description={t('listDescription')} banner="devices">
      {loading && !data ? (
        <LoadingState description={t('loading')} />
      ) : error ? (
        <ErrorState description={error} />
      ) : data === null ? (
        <EmptyState description={t('upgrading')} />
      ) : results.length === 0 ? (
        <EmptyState description={t('listEmpty')} />
      ) : (
        <>
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('colAgent')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colVersion')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colLastContact')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colDevices')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colBacklog')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colCommands')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('common:colStatus')}</DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {results.map((agent) => {
                const { gateway, status } = agent;
                return (
                  <DataTableRow key={gateway.id} {...dataTableLinkedRow}>
                    <DataTableCell className="font-medium text-foreground">
                      <DataTableLink to={`/devices/${encodeURIComponent(gateway.token)}`}>
                        {gateway.name || gateway.token}
                      </DataTableLink>
                    </DataTableCell>
                    <DataTableCell>
                      {status && (
                        <span className="font-mono text-xs text-foreground">
                          {status.version} ({status.os}/{status.arch})
                        </span>
                      )}
                    </DataTableCell>
                    <DataTableCell className="text-muted-foreground">{status && formatTime(status.reportedAt)}</DataTableCell>
                    <DataTableCell className="text-muted-foreground">{agent.deviceCount}</DataTableCell>
                    <DataTableCell className="text-muted-foreground">{status && <Backlog status={status} />}</DataTableCell>
                    <DataTableCell className="text-muted-foreground">
                      {status &&
                        (status.commandsEnabled ? (
                          status.waitingCommands
                        ) : (
                          <Badge variant="secondary" tooltip={t('commandsOffHint')}>
                            {t('commandsOff')}
                          </Badge>
                        ))}
                    </DataTableCell>
                    <DataTableCell>
                      <StatusBadge agent={agent} />
                    </DataTableCell>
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
    </PageShell>
  );
}
