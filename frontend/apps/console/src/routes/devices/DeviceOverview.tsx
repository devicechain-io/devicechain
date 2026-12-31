// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/devices';
import { Suspense, useId, useState, type ReactNode } from 'react';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { useTranslation } from 'react-i18next';
import { ArrowRight, MapPin } from 'lucide-react';
import { hasAuthority, isScoped } from '@devicechain/client';
import { formatUnit } from '@devicechain/dashboards';
import { Sparkline, type TrendPoint } from '@devicechain/widgets';
import { useAuth } from '@/auth/AuthProvider';
import { EventTypeLabel } from '@/components/EventTypeLabel';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { SectionPanel } from '@/components/ui/section-panel';
import { TextTooltip } from '@/components/ui/tooltip';
import { useToast } from '@/components/ui/toast';
import { acknowledgeAlarm, listAlarmsWithNames, type NamedAlarm } from '@/lib/api/alarms';
import { listCommands } from '@/lib/api/command-delivery';
import { getDeviceConfigurationSummary } from '@/lib/api/device-configuration';
import { getDeviceInstalledPosition, getDeviceMetricVocabulary } from '@/lib/api/device-management';
import { getLatestLocation, type LatestMeasurements } from '@/lib/api/device-state';
import { isFinishedUpdate, listDeviceUpdateAssignments } from '@/lib/api/device-updates';
import { DEVICE_TREND_BUCKET_SECONDS, DEVICE_TREND_HOURS, getDeviceReadingTrends, listEvents } from '@/lib/api/event-management';
import { isForbiddenError } from '@/lib/api/errors';
import { commandStatusLabel, updateStateLabel } from '@/lib/enumLabel';
import { formatNumber } from '@/lib/format';
import { cn, formatTime } from '@/lib/utils';
import { AlarmSeverityBadge } from '@/routes/alarms/badges';
import { errMessage } from '@/routes/common';
import type { DeviceSectionId } from './DeviceSection';
import { OVERVIEW_REFRESH_MS, relativeTime, useOverviewQuery, type OverviewQuery } from './device-overview-data';

const DeviceOverviewMap = lazy(() => import('./DeviceOverviewMap'));
const READING_LIMIT = 4;
const TAB = { connectivity: 'connectivity', alarms: 'alarms', events: 'events' } as const;
const PAGE = { pageNumber: 1, pageSize: 6 };
const WAITING_COMMANDS = ['QUEUED', 'HELD', 'PARKED'];

function OpenTab({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <Button variant="ghost" size="sm" className="h-auto min-h-8 shrink-0 whitespace-normal px-2" onClick={onClick}>
      {label}<ArrowRight size={14} aria-hidden />
    </Button>
  );
}

// A relative time whose exact moment shows in the UI tooltip (focusable, so a keyboard reaches it).
function Timestamp({ value, className, children }: { value?: string; className?: string; children: ReactNode }) {
  return (
    <TextTooltip text={value ? formatTime(value) : null}>
      <time dateTime={value} tabIndex={value ? 0 : undefined} className={className}>{children}</time>
    </TextTooltip>
  );
}

function SummaryText({ children }: { children: ReactNode }) {
  return <p className="text-sm text-muted-foreground">{children}</p>;
}

export default function DeviceOverview({
  token, readings, areas, canReadUpdates, openTab,
}: {
  token: string;
  readings: OverviewQuery<LatestMeasurements>;
  areas: string[];
  canReadUpdates: boolean;
  openTab: (tab: DeviceSectionId, hash?: string) => void;
}) {
  const { claims } = useAuth();
  const { t, i18n } = useTranslation(['devices', 'alarms']);
  const { toast } = useToast();
  const readingsId = useId();
  const [showAll, setShowAll] = useState(false);
  const [acknowledging, setAcknowledging] = useState<string | null>(null);
  const [ackRefused, setAckRefused] = useState(false);
  const scoped = isScoped(claims);
  const canReadState = hasAuthority(claims, 'state:read');
  const canReadEvents = hasAuthority(claims, 'event:read');
  const canReadCommands = hasAuthority(claims, 'command:read');
  const canReadAlarms = hasAuthority(claims, 'alarm:read');
  const canReadConfig = !scoped && hasAuthority(claims, 'device:read');
  const canReadLocation = hasAuthority(claims, 'location:read');
  const canReadInstalled = canReadLocation || hasAuthority(claims, 'location:installed:read');
  const refresh = OVERVIEW_REFRESH_MS;

  const now = Date.now();
  const r = (timestamp: string | null | undefined) => relativeTime(timestamp, now, i18n.resolvedLanguage ?? 'en');
  const hasReadings = (readings.data?.value.readings?.length ?? 0) > 0;
  const vocabulary = useOverviewQuery(token, hasReadings, () => getDeviceMetricVocabulary(token));
  const trends = useOverviewQuery(token, canReadEvents && hasReadings, () => getDeviceReadingTrends(token, Date.now()), refresh);
  const fixes = useOverviewQuery(token, canReadLocation, () => getLatestLocation(token), refresh);
  const fix = fixes.data?.value;
  const reported = fix?.kind === 'located' && fix.location.latitude != null && fix.location.longitude != null
    ? fix.location : null;
  const installed = useOverviewQuery(token, canReadInstalled && !reported, () => getDeviceInstalledPosition(token));
  const queued = useOverviewQuery(token, canReadCommands, () =>
    listCommands({ ...PAGE, deviceToken: token, statuses: WAITING_COMMANDS }), refresh);
  const configuration = useOverviewQuery(token, canReadConfig, () => getDeviceConfigurationSummary(token), refresh);
  const updates = useOverviewQuery(token, canReadUpdates, () =>
    listDeviceUpdateAssignments({ ...PAGE, deviceToken: token, currentOnly: true }, { scoped }), refresh);
  const originator = { originatorType: 'device', originatorToken: token };
  const alarms = useOverviewQuery(token, canReadAlarms, () =>
    listAlarmsWithNames({ ...PAGE, ...originator, state: 'ACTIVE' }), refresh);
  const alarmHistory = useOverviewQuery(token, canReadAlarms, () => listAlarmsWithNames({ ...PAGE, ...originator }), refresh);
  const commands = useOverviewQuery(token, canReadCommands, () => listCommands({ ...PAGE, deviceToken: token }), refresh);
  const events = useOverviewQuery(token, canReadEvents, () => listEvents({ ...PAGE, deviceToken: token }), refresh);

  const activeAlarms = alarms.data?.value.results ?? [];
  const alarming = new Set(activeAlarms.map((alarm) => alarm.metricKey));
  const metrics = new Map(vocabulary.data?.value?.map((metric, index) => [metric.metricKey, { ...metric, index }]));
  // Active alarm readings first, then the order of the published profile, then other readings.
  const allReadings = [...(readings.data?.value.readings ?? [])].sort((a, b) =>
    Number(alarming.has(b.name)) - Number(alarming.has(a.name))
    || (metrics.get(a.name)?.index ?? Infinity) - (metrics.get(b.name)?.index ?? Infinity)
    || a.name.localeCompare(b.name, i18n.resolvedLanguage),
  );
  const series = new Map<string, TrendPoint[]>();
  for (const bucket of trends.data?.value ?? []) {
    const at = Date.parse(bucket.bucketStart);
    if (bucket.avg == null || !Number.isFinite(at)) continue;
    const points = series.get(bucket.name) ?? [];
    points.push({ at, value: bucket.avg });
    series.set(bucket.name, points);
  }
  const visibleReadings = showAll ? allReadings : allReadings.slice(0, READING_LIMIT);

  const acknowledge = async (alarm: NamedAlarm) => {
    setAcknowledging(alarm.token);
    try {
      await acknowledgeAlarm(alarm.token);
      toast(t('alarms:ackAcknowledged'));
      alarms.refetch();
      alarmHistory.refetch();
    } catch (err) {
      if (isForbiddenError(err)) setAckRefused(true);
      else toast(errMessage(err), 'error');
    } finally {
      setAcknowledging(null);
    }
  };

  const work: { label: string; tab: DeviceSectionId }[] = [];
  const queuedCount = queued.data?.value.pagination?.totalRecords;
  if (queuedCount != null && queuedCount > 0) work.push({ label: t('overviewQueued', { count: queuedCount }), tab: 'commands' });
  const config = configuration.data?.value;
  if (config?.pending) work.push({ label: t('overviewConfigPending'), tab: 'configuration' });
  for (const update of (updates.data?.value.results ?? []).filter((row) => !isFinishedUpdate(row.attempt.state)).slice(0, 2)) {
    work.push({
      label: t('overviewUpdatePending', { name: update.artifact?.name || update.component, status: updateStateLabel(t, update.attempt.state) }),
      tab: 'updates',
    });
  }
  const pendingSources = [queued, configuration, updates];
  const historySources = [events, commands, alarmHistory, configuration, updates];
  const timeline: { id: string; time: string; label: ReactNode; tab: DeviceSectionId; hash?: string }[] = [];
  for (const event of events.data?.value.results ?? []) {
    if (event.occurredTime) timeline.push({ id: `event-${event.id}`, time: event.occurredTime, label: <EventTypeLabel eventType={event.eventType} />, tab: 'events' });
  }
  for (const command of commands.data?.value.results ?? []) {
    const time = command.respondedTime ?? command.sentTime ?? command.queuedTime;
    if (time) timeline.push({
      id: `command-${command.token}`, time, tab: 'commands', hash: `#command-${encodeURIComponent(command.token)}`,
      label: t('overviewCommandActivity', { name: command.name, status: commandStatusLabel(t, command.status) }),
    });
  }
  for (const alarm of alarmHistory.data?.value.results ?? []) {
    const time = alarm.clearedTime ?? alarm.acknowledgedTime ?? alarm.raisedTime;
    if (time) timeline.push({
      id: `alarm-${alarm.token}`, time, tab: 'alarms',
      label: t(alarm.clearedTime ? 'overviewAlarmCleared' : alarm.acknowledgedTime ? 'overviewAlarmAcked' : 'overviewAlarmRaised',
        { name: alarm.alarmName || alarm.alarmKey }),
    });
  }
  if (config?.reported?.reportedAt) timeline.push({
    id: 'configuration-report', time: config.reported.reportedAt, tab: 'configuration', label: t('overviewConfigReport'),
  });
  if (config?.desired?.createdAt) timeline.push({
    id: 'configuration-desired', time: config.desired.createdAt, tab: 'configuration', label: t('overviewConfigChanged'),
  });
  for (const update of updates.data?.value.results ?? []) {
    const time = update.attempt.lastReportAt ?? update.createdAt;
    if (time) timeline.push({
      id: `update-${update.token}`, time, tab: 'updates',
      label: t('overviewUpdatePending', { name: update.artifact?.name || update.component, status: updateStateLabel(t, update.attempt.state) }),
    });
  }
  const recent = timeline.filter(({ time }) => Number.isFinite(Date.parse(time)))
    .sort((a, b) => Date.parse(b.time) - Date.parse(a.time)).slice(0, PAGE.pageSize);

  const position = reported ?? installed.data?.value;
  const coordinates = position?.latitude != null && position.longitude != null
    ? { latitude: position.latitude, longitude: position.longitude }
    : null;
  const mayAcknowledge = hasAuthority(claims, 'alarm:write') && !ackRefused;
  const alarmCount = alarms.data?.value.pagination?.totalRecords;
  const showReadings = canReadState && !!(readings.data || readings.loading || readings.error);
  const showAlarms = canReadAlarms && !!(alarms.data || alarms.loading || alarms.error);
  const showLocation = !!coordinates || areas.length > 0 || (canReadLocation && fix?.kind === 'never-located');
  const showWork = pendingSources.some(({ data, error }) => data || error);
  const showActivity = historySources.some(({ data, error }) => data || error);
  const split = (showReadings || showLocation) && (showAlarms || showWork || showActivity);
  return (
    <div className={cn('grid min-w-0 items-start gap-4', split && 'lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]')}>
      {showReadings && (
        <SectionPanel
          className="min-w-0 lg:col-start-1 p-4 sm:p-5"
          title={t('overviewReadings')}
          description={series.size > 0 ? t('overviewTrendWindow', { count: DEVICE_TREND_HOURS }) : undefined}
          action={<OpenTab label={t('tabConnectivity')} onClick={() => openTab(TAB.connectivity)} />}
        >
          {visibleReadings.length === 0 && <SummaryText>{t(readings.error ? 'overviewUnavailable' : readings.loading ? 'overviewLoading' : 'overviewNoReadings')}</SummaryText>}
          <ul id={readingsId} className="grid grid-cols-2 gap-2.5">
            {visibleReadings.map((reading) => {
              const metric = metrics.get(reading.name);
              const points = series.get(reading.name);
              return (
                <li key={reading.name} className="flex min-w-0 flex-col gap-1.5 rounded-md border border-border bg-muted/25 p-3">
                  <h3 className="wrap-anywhere text-sm font-medium">{reading.name}</h3>
                  <div className="flex flex-wrap items-baseline gap-x-1.5">
                    <span className="wrap-anywhere text-xl font-semibold tabular-nums">
                      {reading.textValue ?? (reading.value != null ? formatNumber(reading.value) : t('overviewUnknown'))}
                    </span>
                    {metric?.unit && <span className="wrap-anywhere text-sm text-muted-foreground">{formatUnit(metric.unit)}</span>}
                  </div>
                  <Timestamp value={reading.occurredTime ?? undefined} className="text-xs text-muted-foreground">
                    {r(reading.occurredTime) ?? t('overviewUnknownAge')}
                  </Timestamp>
                  {reading.value != null && points && points.length > 0 && (
                    <div className="mt-auto pt-1.5">
                      <Sparkline points={points} height={24} bucketSeconds={DEVICE_TREND_BUCKET_SECONDS}
                        label={t('overviewTrend', { name: reading.name, count: DEVICE_TREND_HOURS })} />
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
          {allReadings.length > READING_LIMIT && (
            <Button className="mt-3" size="sm" variant="outline" aria-controls={readingsId} aria-expanded={showAll} onClick={() => setShowAll(!showAll)}>
              {showAll ? t('overviewShowFewer') : t('overviewShowAll', { count: allReadings.length })}
            </Button>
          )}
        </SectionPanel>
      )}
      <div className={cn('grid min-w-0 gap-4 empty:hidden', split && 'lg:col-start-2')}>
        {showAlarms && (
          <SectionPanel className="min-w-0 p-4 sm:p-5" title={t('overviewAlarms')}
            action={<OpenTab label={t('tabAlarms')} onClick={() => openTab(TAB.alarms)} />}>
            {activeAlarms.length === 0 ? (
              <SummaryText>{t(alarms.error ? 'overviewUnavailable' : alarms.loading ? 'overviewLoading' : 'overviewNoAlarms')}</SummaryText>
            ) : (
              <ul className="divide-y divide-border">
                {activeAlarms.map((alarm) => (
                  <li key={alarm.token} className="flex flex-wrap items-center justify-between gap-2 py-2 first:pt-0 last:pb-0">
                    <div className="min-w-0 flex-1 basis-36 space-y-1">
                      <p className="wrap-anywhere text-sm font-medium">{alarm.alarmName || alarm.alarmKey}</p>
                      <div className="flex flex-wrap items-center gap-2">
                        <AlarmSeverityBadge severity={alarm.severity} />
                        <Timestamp value={alarm.raisedTime ?? undefined} className="text-xs text-muted-foreground">
                          {r(alarm.raisedTime) ?? t('overviewUnknownAge')}
                        </Timestamp>
                      </div>
                    </div>
                    {alarm.acknowledged ? <Badge variant="outline">{t('alarms:ackAcknowledged')}</Badge> : mayAcknowledge && (
                      <Button size="sm" variant="outline" disabled={acknowledging !== null || !alarms.current}
                        loading={acknowledging === alarm.token} onClick={() => void acknowledge(alarm)}
                        aria-label={t('overviewAcknowledge', { name: alarm.alarmName || alarm.alarmKey })}>
                        {t('alarms:acknowledge')}
                      </Button>
                    )}
                  </li>
                ))}
              </ul>
            )}
            {alarmCount != null && alarmCount > activeAlarms.length &&
              <p className="mt-2 text-xs text-muted-foreground">{t('overviewAlarmCount', { count: alarmCount })}</p>}
          </SectionPanel>
        )}
        {showWork && (
          <SectionPanel title={t('overviewPending')} className="min-w-0 p-4 sm:p-5">
            {work.length > 0 ? (
              <ul className="divide-y divide-border">
                {work.map(({ label, tab }, index) => (
                  <li key={`${tab}-${index}`}>
                    <Button variant="ghost" size="sm" className="h-auto min-h-9 w-full justify-between whitespace-normal px-1.5 text-left"
                      onClick={() => openTab(tab)}>
                      <span className="min-w-0 wrap-anywhere">{label}</span><ArrowRight size={14} aria-hidden />
                    </Button>
                  </li>
                ))}
              </ul>
            ) : <SummaryText>{t(pendingSources.some(({ error }) => error) ? 'overviewUnavailable' : 'overviewNoWork')}</SummaryText>}
          </SectionPanel>
        )}
      </div>
      {showLocation && (
        <SectionPanel title={t('overviewLocation')} className="min-w-0 lg:col-start-1 p-4 sm:p-5">
          {coordinates ? (
            <div className="space-y-2">
              <Suspense fallback={<SummaryText>{t('overviewMapLoading')}</SummaryText>}>
                <DeviceOverviewMap {...coordinates} />
              </Suspense>
              <p className="flex flex-wrap items-center gap-x-2 text-sm">
                <MapPin size={14} aria-hidden />
                <span>{t(reported ? 'overviewReportedPosition' : 'overviewInstalledPosition')}</span>
                <span className="text-muted-foreground" dir="ltr">{coordinates.latitude.toFixed(5)}, {coordinates.longitude.toFixed(5)}</span>
                {reported && <Timestamp value={reported.occurredTime ?? undefined} className="text-muted-foreground">{r(reported.occurredTime)}</Timestamp>}
              </p>
            </div>
          ) : areas.length === 0 && <SummaryText>{t('overviewNoPosition')}</SummaryText>}
          {areas.length > 0 && <p className="mt-1 wrap-anywhere text-sm">{areas.join(', ')}</p>}
        </SectionPanel>
      )}
      {showActivity && (
        <SectionPanel title={t('overviewActivity')} className={cn('min-w-0 p-4 sm:p-5', split && 'lg:col-start-2')}
          action={events.data && <OpenTab label={t('tabEvents')} onClick={() => openTab(TAB.events)} />}>
          {recent.length > 0 ? (
            <ol className="space-y-2 border-s border-border ps-3">
              {recent.map(({ id, time, label, tab, hash }) => (
                <li key={id} className="relative flex min-w-0 flex-wrap items-baseline gap-x-2 before:absolute before:-start-[16px] before:top-3 before:size-1.5 before:rounded-full before:bg-primary">
                  <Button size="sm" variant="ghost" className="h-auto min-h-7 max-w-full whitespace-normal px-1 text-left"
                    onClick={() => openTab(tab, hash)}><span className="wrap-anywhere">{label}</span></Button>
                  <Timestamp value={time} className="ps-1 text-xs text-muted-foreground">{r(time)}</Timestamp>
                </li>
              ))}
            </ol>
          ) : <SummaryText>{t(historySources.some(({ error }) => error) ? 'overviewUnavailable' : 'overviewNoActivity')}</SummaryText>}
        </SectionPanel>
      )}
    </div>
  );
}
