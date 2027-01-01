// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The board reports the signed-in person set up or receives: published dashboards sent by email on a
// schedule. Whoever may manage a report also edits, pauses and deletes it here and reads what became
// of each sending; everybody can stop a report for themselves.

import { useState } from 'react';
import { MoreHorizontal, Plus } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useQuery } from '@/lib/hooks/use-query';
import {
  deleteBoardReport,
  listBoardReports,
  pauseBoardReport,
  setBoardReportDelivery,
  testBoardReport,
  type BoardReport,
} from '@/lib/api/board-reports';
import { formatTime } from '@/lib/utils';
import { errMessage, useReload } from '@/routes/common';
import { FormDrawer } from '@/components/registry';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { IconButton } from '@/components/ui/icon-button';
import { HintText } from '@/components/ui/hint-text';
import { PageShell } from '@/components/ui/page-shell';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { RecordCell } from '@/components/ui/record-cell';
import { EmptyState } from '@/components/ui/empty-state';
import { Pagination } from '@/components/ui/pagination';
import { useToast } from '@/components/ui/toast';
import { useConfirm } from '@/components/ui/confirm-dialog';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
} from '@/components/ui/data-table';
import { ReportForm } from './ReportForm';
import { ReportHistory } from './ReportHistory';
import { scheduleOf, weekdayName } from './schedule';
import '@/i18n/lazy/boardReports';

const pageSize = 20;
/** How long before the owner's permission ends the list starts to say so. */
const RENEW_NOTICE_MS = 14 * 24 * 60 * 60 * 1000;

type Open = { view: 'form'; report?: BoardReport } | { view: 'history'; report: BoardReport };

function ScheduleText({ report }: { report: BoardReport }) {
  const { t, i18n } = useTranslation('boardReports');
  const schedule = scheduleOf(report.cron);
  const at = { time: schedule.time, zone: report.timeZone };
  switch (schedule.repeat) {
    case 'daily':
      return t('everyDay', at);
    case 'weekly': {
      const names = schedule.weekdays.map((day) => weekdayName(day, i18n.language));
      return t('everyWeek', { ...at, days: names.join(', ') });
    }
    case 'monthly':
      return t('everyMonth', { ...at, day: schedule.dayOfMonth });
    default:
      return t('customSchedule', { cron: report.cron, zone: report.timeZone });
  }
}

function ReportState({ report, stopped }: { report: BoardReport; stopped: boolean }) {
  const { t } = useTranslation('boardReports');
  const ends = Date.parse(report.permissionExpiresAt);
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      {report.pausedAt ? (
        <Badge variant="warning" tooltip={formatTime(report.pausedAt)}>
          {t(report.pauseReason === 'ADMINISTRATOR' ? 'pausedByAdministrator' : 'paused')}
        </Badge>
      ) : ends <= Date.now() ? (
        <Badge variant="destructive" tooltip={t('endedHint')}>{t('ended')}</Badge>
      ) : (
        <Badge variant="success">{t('active')}</Badge>
      )}
      {!report.pausedAt && ends > Date.now() && ends - Date.now() < RENEW_NOTICE_MS && (
        <Badge variant="warning" tooltip={t('endedHint')}>{t('endsAt', { date: formatTime(report.permissionExpiresAt) })}</Badge>
      )}
      {stopped && <Badge variant="secondary" tooltip={t('stoppedHint')}>{t('stoppedForMe')}</Badge>}
    </span>
  );
}

export default function BoardReportsPage() {
  const { t } = useTranslation(['boardReports', 'common']);
  const { toast } = useToast();
  const confirm = useConfirm();
  const { claims } = useAuth();
  const me = (claims?.username ?? '').toLowerCase();
  const canWrite = hasAuthority(claims, 'report:write');
  const [pageNumber, setPageNumber] = useState(1);
  const [open, setOpen] = useState<Open | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [version, reload] = useReload();
  const { data, loading, error, refetch } = useQuery(() => listBoardReports({ pageNumber, pageSize }), [pageNumber, version]);
  const results = data?.results ?? [];

  const openForm = (report?: BoardReport) => setOpen({ view: 'form', report });
  const openHistory = (report: BoardReport) => setOpen({ view: 'history', report });

  const run = async (report: BoardReport, action: () => Promise<void>) => {
    setBusy(report.token);
    try {
      await action();
    } catch (err) {
      toast(errMessage(err), 'error');
    } finally {
      setBusy(null);
    }
  };

  const pause = (report: BoardReport) =>
    run(report, async () => {
      await pauseBoardReport(report.token);
      toast(t('pausedToast', { name: report.name }));
      reload();
    });

  const deliver = (report: BoardReport, receive: boolean) =>
    run(report, async () => {
      await setBoardReportDelivery(report.token, receive);
      toast(t(receive ? 'resumedForMeToast' : 'stoppedForMeToast', { name: report.name }));
      reload();
    });

  const test = (report: BoardReport) =>
    run(report, async () => {
      const { sentTo, withheld } = await testBoardReport(report.token);
      toast(t('testSentToast', { email: sentTo }));
      if (withheld?.length) {
        toast(t('testWithheldToast', { people: withheld.join(', ') }), 'info');
      }
    });

  const remove = async (report: BoardReport) => {
    const confirmed = await confirm({
      title: t('deleteTitle'),
      description: t('deleteConfirm', { name: report.name }),
      confirmLabel: t('common:delete'),
    });
    if (!confirmed) return;
    await run(report, async () => {
      if (!(await deleteBoardReport(report.token))) {
        toast(t('common:notDeletedToast', { token: report.token }), 'error');
        reload();
        return;
      }
      toast(t('deletedToast', { name: report.name }));
      if (results.length === 1 && pageNumber > 1) setPageNumber(pageNumber - 1);
      else reload();
    });
  };

  return (
    <PageShell
      title={t('title')}
      description={t('listDescription')}
      banner="dashboard"
      action={
        canWrite && data?.enabled ? (
          <Button onClick={() => openForm()} data-shot="new-button">
            <Plus size={16} /> {t('newReport')}
          </Button>
        ) : undefined
      }
    >
      <FormDrawer
        shot={open?.view === 'history' ? 'board-report-history' : 'board-report'}
        open={open !== null}
        onOpenChange={(isOpen) => !isOpen && setOpen(null)}
        title={
          open?.view === 'history'
            ? t('historyOf', { name: open.report.name })
            : open?.report
              ? t('editReport', { name: open.report.name })
              : t('newReport')
        }
      >
        {open?.view === 'history' && <ReportHistory token={open.report.token} />}
        {open?.view === 'form' && (
          <ReportForm
            report={open.report}
            csvOffered={data?.csvOffered ?? false}
            onDone={(name) => {
              toast(t('savedToast', { name }));
              setOpen(null);
              reload();
            }}
          />
        )}
      </FormDrawer>
      {data && !data.enabled && <HintText size="md" className="mb-4">{t('notEnabled')}</HintText>}
      {loading && !data ? (
        <LoadingState description={t('common:loading')} />
      ) : error ? (
        <ErrorState description={error} onRetry={refetch} />
      ) : data === null ? (
        <EmptyState description={t('upgrading')} />
      ) : results.length === 0 ? (
        <EmptyState description={t('listEmpty')} create={canWrite && data?.enabled ? { label: t('newReport'), onClick: () => openForm() } : undefined} />
      ) : (
        <>
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('common:colName')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colDashboard')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colOwner')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colSchedule')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colNext')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('common:colStatus')}</DataTableHeaderCell>
              <DataTableHeaderCell> </DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {results.map((report) => {
                const mine = report.owner.toLowerCase() === me;
                const recipient = report.recipients.find(({ email }) => email.toLowerCase() === me);
                const canEdit = report.canManage && canWrite && data!.enabled;
                return (
                  <DataTableRow key={report.token}>
                    <DataTableCell>
                      <RecordCell record={report} onOpen={canEdit ? () => openForm(report) : undefined} />
                    </DataTableCell>
                    <DataTableCell className="font-mono text-xs text-muted-foreground">{report.dashboardToken}</DataTableCell>
                    <DataTableCell className="text-muted-foreground" data-shot-pii>{report.owner}</DataTableCell>
                    <DataTableCell className="text-muted-foreground">
                      <ScheduleText report={report} />
                      {report.attachCsv && (
                        <Badge variant="secondary" className="ml-1.5" tooltip={t('csvBadgeHint')}>{t('csvBadge')}</Badge>
                      )}
                    </DataTableCell>
                    <DataTableCell className="text-muted-foreground">
                      {report.nextSendAt ? formatTime(report.nextSendAt) : '—'}
                    </DataTableCell>
                    <DataTableCell><ReportState report={report} stopped={recipient?.stopped ?? false} /></DataTableCell>
                    <DataTableCell className="text-right">
                      {(report.canManage || recipient) && (
                        <DropdownMenu>
                          <DropdownMenuTrigger asChild>
                            <IconButton label={t('actionsFor', { name: report.name })} size="sm" disabled={busy === report.token}>
                              <MoreHorizontal size={16} />
                            </IconButton>
                          </DropdownMenuTrigger>
                          <DropdownMenuContent align="end">
                            {mine && canWrite && data!.enabled && (
                              <DropdownMenuItem onClick={() => void test(report)}>{t('sendTest')}</DropdownMenuItem>
                            )}
                            {report.canManage && (
                              <DropdownMenuItem onClick={() => openHistory(report)}>{t('history')}</DropdownMenuItem>
                            )}
                            {recipient && (
                              <DropdownMenuItem onClick={() => void deliver(report, recipient.stopped)}>
                                {t(recipient.stopped ? 'resumeForMe' : 'stopForMe')}
                              </DropdownMenuItem>
                            )}
                            {report.canManage && (
                              <>
                                <DropdownMenuSeparator />
                                {report.pausedAt
                                  ? canEdit && (
                                      <DropdownMenuItem onClick={() => openForm(report)}>{t('resume')}</DropdownMenuItem>
                                    )
                                  : <DropdownMenuItem onClick={() => void pause(report)}>{t('pause')}</DropdownMenuItem>}
                                <DropdownMenuItem className="text-destructive" onClick={() => void remove(report)}>
                                  {t('common:delete')}
                                </DropdownMenuItem>
                              </>
                            )}
                          </DropdownMenuContent>
                        </DropdownMenu>
                      )}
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
