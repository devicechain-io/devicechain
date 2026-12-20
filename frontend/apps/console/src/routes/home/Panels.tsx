// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { TextTooltip } from '@/components/ui/tooltip';
import { type ReactNode } from 'react';
import { ChevronRight, LayoutDashboard } from 'lucide-react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { SectionPanel } from '@/components/ui/section-panel';
import { listAlarmsWithNames } from '@/lib/api/alarms';
import { listBulkChanges } from '@/lib/api/bulk-changes';
import type { DashboardListItem } from '@/lib/api/dashboard-list';
import { listRolloutSummaries } from '@/lib/api/update-management';
import type { ProposalArea } from '@/lib/proposal-areas';
import { formatDateTime, formatNumber } from '@/lib/format';
import { useQuery, type QueryState } from '@/lib/hooks/use-query';
import { originatorDevicePath, originatorLabel } from '@/routes/alarms/alarmDisplay';
import { AlarmSeverityBadge } from '@/routes/alarms/badges';
import { RolloutStateBadge } from '@/routes/updates/rolloutBadges';
import '@/i18n/lazy/home';
import { HOME_ROWS, WORK_PAGE_SIZE, proposalsForReview, readPanel, recentDisconnects } from './queries';

const panelClass = 'min-w-0 p-4 sm:p-5';
const rowListClass = 'divide-y divide-border border-y border-border';
const rowClass = 'flex min-w-0 items-center justify-between gap-3 py-3';
const workRowClass = 'flex flex-wrap items-center justify-between gap-x-2 gap-y-1 py-2.5';
const bulkChangesPath = '/bulk-changes';
const rolloutsPath = '/updates/rollouts';
const approvalsPath = '/approvals';
const dashboardsPath = '/dashboards';

function PanelLink({ to, label, children }: { to: string; label?: string; children: ReactNode }) {
  return (
    <Link to={to} aria-label={label} className="inline-block rounded-sm font-medium text-foreground underline decoration-muted-foreground/60 underline-offset-4 hover:decoration-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring">
      {children}
    </Link>
  );
}

export function PanelNote({ children }: { children: ReactNode }) {
  return <p className="py-2 text-sm text-muted-foreground">{children}</p>;
}

function Panel<T>({
  title, description, query, link, children,
}: {
  title: string;
  description?: string;
  query: QueryState<T | null>;
  link?: { to: string; label: string };
  children: (value: T) => ReactNode;
}) {
  const { t } = useTranslation('home');
  if (query.current === null) return null;
  return (
    <SectionPanel title={title} description={description} className={panelClass}>
      {query.loading ? <LoadingState className="h-24" description={t('loadingPanel', { panel: title })} />
        : query.error ? <ErrorState className="h-auto py-3" onRetry={query.refetch} description={t('loadFailed', { panel: title })} />
          : query.current !== undefined && children(query.current)}
      {link && (
        <Button asChild variant="link" size="sm" className="mt-2 h-auto min-h-9 whitespace-normal p-0 text-start text-foreground">
          <Link to={link.to}>{link.label}<ChevronRight aria-hidden /></Link>
        </Button>
      )}
    </SectionPanel>
  );
}

function Age({ value }: { value: string | null | undefined }) {
  const { i18n, t } = useTranslation('home');
  const timestamp = value ? Date.parse(value) : NaN;
  if (!Number.isFinite(timestamp) || !value) return <span>{t('timeUnknown')}</span>;
  const minutes = Math.floor(Math.max(0, Date.now() - timestamp) / 60_000);
  const unit = minutes < 60 ? 'minute' : minutes < 1440 ? 'hour' : 'day';
  const amount = Math.floor(minutes / (unit === 'minute' ? 1 : unit === 'hour' ? 60 : 1440));
  const relative = new Intl.RelativeTimeFormat(i18n.resolvedLanguage ?? 'en').format(-amount, unit);
  return (
    <TextTooltip text={formatDateTime(value)} showOnTouch>
      <time dateTime={value} tabIndex={0}>{minutes === 0 ? t('justNow') : relative}</time>
    </TextTooltip>
  );
}

const activeAlarmsPath = '/alarms?state=ACTIVE';

export function AlarmsPanel({ canReadDevices }: { canReadDevices: boolean }) {
  const { t } = useTranslation('home');
  const query = useQuery(() => readPanel(() => listAlarmsWithNames({ pageNumber: 1, pageSize: HOME_ROWS, state: 'ACTIVE' })));
  return (
    <Panel title={t('alarms')} query={query} link={{ to: activeAlarmsPath, label: t('allAlarms') }}>
      {({ results, pagination }) => results.length === 0 ? <PanelNote>{t('noAlarms')}</PanelNote> : (
        <>
          <p className="-mt-2 mb-3 text-sm text-muted-foreground">{pagination.totalRecords == null
            ? t('newestAlarms')
            : t('alarmTotal', { shown: formatNumber(results.length), total: formatNumber(pagination.totalRecords) })}</p>
          <ul className={rowListClass}>
            {results.map((alarm) => {
              const device = canReadDevices ? originatorDevicePath(alarm) : null;
              const to = device ? `${device}?tab=alarms` : `${activeAlarmsPath}&severity=${encodeURIComponent(alarm.severity)}`;
              const originator = alarm.originatorName || originatorLabel(alarm);
              const name = alarm.alarmName || alarm.alarmKey;
              return (
                <li key={alarm.token} className={rowClass}>
                  <div className="min-w-0 break-words">
                    <PanelLink to={to} label={t('alarmOnDevice', { alarm: name, device: originator })}>
                      {name}
                      <span className="mt-0.5 block text-sm font-normal text-muted-foreground">{originator}</span>
                    </PanelLink>
                  </div>
                  <div className="flex shrink-0 flex-col items-end gap-1 text-xs text-muted-foreground">
                    <AlarmSeverityBadge severity={alarm.severity} />
                    <Age value={alarm.raisedTime} />
                  </div>
                </li>
              );
            })}
          </ul>
        </>
      )}
    </Panel>
  );
}

export function DisconnectsPanel({ canReadDevices }: { canReadDevices: boolean }) {
  const { t } = useTranslation('home');
  const query = useQuery(() => readPanel(() => recentDisconnects(Date.now(), canReadDevices)), [], [canReadDevices]);
  return (
    <Panel title={t('disconnects')} description={t('disconnectsDescription')} query={query}>
      {({ rows, limited, missingState }) => (
        <>
          {rows.length > 0 ? (
            <ul className={rowListClass}>
              {rows.map(({ deviceToken, name, presenceTime }) => (
                <li key={deviceToken} className={rowClass}>
                  <div className="min-w-0 break-words">
                    {canReadDevices
                      ? <PanelLink to={`/devices/${encodeURIComponent(deviceToken)}?tab=connectivity`}>{name || deviceToken}</PanelLink>
                      : <span className="font-medium">{deviceToken}</span>}
                    {canReadDevices && name && <span className="mt-0.5 block text-sm text-muted-foreground">{deviceToken}</span>}
                  </div>
                  <span className="shrink-0 text-xs text-muted-foreground"><Age value={presenceTime} /></span>
                </li>
              ))}
            </ul>
          ) : <PanelNote>{t(limited || missingState ? 'noConfirmedDisconnects' : 'noDisconnects')}</PanelNote>}
          {limited && <PanelNote>{t('limitedDisconnects')}</PanelNote>}
          {missingState && <PanelNote>{t('disconnectStateUnknown')}</PanelNote>}
        </>
      )}
    </Panel>
  );
}

export function BulkChangesPanel() {
  const { t } = useTranslation(['home', 'bulkChanges']);
  const query = useQuery(() => readPanel(() => listBulkChanges({ pageNumber: 1, pageSize: WORK_PAGE_SIZE })));
  return (
    <Panel title={t('bulk')} query={query} link={{ to: bulkChangesPath, label: t('allBulk') }}>
      {({ results, pagination }) => {
        const rows = results.filter(({ dispatch, evidence }) =>
          dispatch === 'PLANNING' || dispatch === 'READY' || dispatch === 'RUNNING' ||
          dispatch === 'PAUSED' || dispatch === 'DISPATCHED' && evidence === 'OPEN');
        const limited = pagination.totalRecords == null
          ? results.length >= WORK_PAGE_SIZE
          : pagination.totalRecords > results.length;
        if (rows.length === 0) return <PanelNote>{t(limited ? 'noRecentBulk' : 'noBulk')}</PanelNote>;
        return <ul className={rowListClass}>{rows.slice(0, 3).map((row) => (
          <li key={row.token} className={workRowClass}>
            <div className="min-w-0 break-words">
              <PanelLink to={`${bulkChangesPath}/${encodeURIComponent(row.token)}`}>{row.name || row.token}</PanelLink>
            </div>
            <Badge variant={row.dispatch === 'PAUSED' ? 'warning' : 'secondary'}>
              {row.dispatch === 'DISPATCHED' ? t('awaitingEvidence') : t(`bulkChanges:dispatch_${row.dispatch}`)}
            </Badge>
          </li>
        ))}</ul>;
      }}
    </Panel>
  );
}

export function RolloutsPanel() {
  const { t } = useTranslation('home');
  const query = useQuery(() => readPanel(async () => {
    const [running, paused] = await Promise.all([
      listRolloutSummaries({ pageNumber: 1, pageSize: 3, state: 'RUNNING' }),
      listRolloutSummaries({ pageNumber: 1, pageSize: 3, state: 'PAUSED' }),
    ]);
    return [...paused, ...running];
  }));
  return (
    <Panel title={t('rollouts')} query={query} link={{ to: rolloutsPath, label: t('allRollouts') }}>
      {(rows) => rows.length === 0 ? <PanelNote>{t('noRollouts')}</PanelNote> : (
        <ul className={rowListClass}>{rows.map((row) => (
          <li key={row.token} className={workRowClass}>
            <div className="min-w-0 break-words">
              <PanelLink to={`${rolloutsPath}/${encodeURIComponent(row.token)}`}>{row.name || row.token}</PanelLink>
            </div>
            <RolloutStateBadge state={row.state} />
          </li>
        ))}</ul>
      )}
    </Panel>
  );
}

export function ApprovalsPanel({ area, username }: { area: ProposalArea; username: string }) {
  const { t } = useTranslation(['home', 'approvals']);
  const query = useQuery(() => readPanel(() => proposalsForReview(area, username, Date.now())), [], [area, username]);
  return (
    <Panel title={t(area === 'command-delivery' ? 'commandApprovals' : 'alarmApprovals')} query={query}
      link={{ to: approvalsPath, label: t('approvalInbox') }}>
      {({ rows, limited }) => rows.length === 0 ? <PanelNote>{t(limited ? 'noRecentApprovals' : 'noApprovals')}</PanelNote> : (
        <ul className={rowListClass}>{rows.slice(0, 3).map((row) => (
          <li key={row.token} className={rowClass}>
            <div className="min-w-0 break-words">
              <PanelLink to={row.path}>{t(`approvals:${row.kind}`)}</PanelLink>
              <p className="mt-0.5 text-sm text-muted-foreground">{row.proposerClient}</p>
            </div>
          </li>
        ))}</ul>
      )}
    </Panel>
  );
}

export const dashboardPath = (token: string) => `${dashboardsPath}/${encodeURIComponent(token)}`;

export function DashboardsPanel({ query }: { query: QueryState<DashboardListItem[] | null> }) {
  const { t } = useTranslation('home');
  return (
    <Panel title={t('dashboards')} query={query} link={{ to: dashboardsPath, label: t('allDashboards') }}>
      {(rows) => rows.length === 0 ? <PanelNote>{t('noDashboards')}</PanelNote> : (
        <ul className={rowListClass}>
          {rows.map((row) => (
            <li key={row.token} className="min-w-0">
              <Link to={dashboardPath(row.token)} className="flex min-h-10 items-center gap-3 rounded-sm py-2 text-sm font-medium hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring">
                <LayoutDashboard aria-hidden className="size-4 shrink-0 text-primary" />
                <span className="min-w-0 flex-1 break-words">{row.name || row.token}</span>
                <ChevronRight aria-hidden className="size-4 shrink-0 text-muted-foreground" />
              </Link>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}
