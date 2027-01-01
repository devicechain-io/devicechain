// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Creates a board report, or replaces one: a save always sends the whole definition, makes the
// signed-in person its owner and ends a pause.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useQuery } from '@/lib/hooks/use-query';
import { saveBoardReport, type BoardReport } from '@/lib/api/board-reports';
import { listDashboards } from '@/lib/api/dashboard-list';
import { listAll } from '@/lib/api/list-all';
import { listAllMembers } from '@/lib/api/members';
import { listNotificationChannelRecords } from '@/lib/api/notifications';
import { optionOf } from '@/lib/api/pickers';
import { errMessage } from '@/routes/common';
import { timeZoneChoices } from '@/routes/maintenance-windows/slots';
import { Button } from '@/components/ui/button';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { Combobox, type ComboboxOption } from '@/components/ui/combobox';
import { TimeField } from '@/components/ui/date-time-field';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { HintText } from '@/components/ui/hint-text';
import { Input } from '@/components/ui/input';
import { MultiSelect } from '@/components/ui/multi-select';
import { SegmentedControl } from '@/components/ui/segmented-control';
import { Select, SelectItem } from '@/components/ui/select';
import { IdField } from '@/components/ui/id-field';
import '@/i18n/lazy/boardReports';
import { cronOf, DEFAULT_SCHEDULE, scheduleOf, weekdayName, WINDOW_FOR, type Repeat } from './schedule';

const ENTITY = 'board-report' as const;
const SMTP = 'smtp';
const CRON_PLACEHOLDER = '0 7 1 1,4,7,10 *';
const MAX_RECIPIENTS = 20;
const REPEATS: Repeat[] = ['daily', 'weekly', 'monthly', 'custom'];
const WINDOWS = [1, 7, 31];
const WEEKDAYS = [1, 2, 3, 4, 5, 6, 0];
const MONTH_DAYS = Array.from({ length: 31 }, (_, i) => i + 1);

/** The options, with the value in use added when the list does not hold it. */
const withCurrent = (options: ComboboxOption[], current: string): ComboboxOption[] =>
  !current || options.some(({ value }) => value === current) ? options : [{ value: current }, ...options];

export function ReportForm({
  report,
  csvOffered,
  onDone,
}: {
  report?: BoardReport;
  /** False while an older service may answer, which does not know CSV files. */
  csvOffered: boolean;
  onDone: (name: string) => void;
}) {
  const { t, i18n } = useTranslation(['boardReports', 'common']);
  const { claims } = useAuth();
  const me = claims?.username ?? '';
  const mayReadChannels = hasAuthority(claims, 'notification:read');
  const mayReadMembers = hasAuthority(claims, 'member:read');

  const [name, setName] = useState(report?.name ?? '');
  const [token, setToken] = useState(report?.token ?? '');
  const [dashboard, setDashboard] = useState(report?.dashboardToken ?? '');
  const [channel, setChannel] = useState(report?.channelToken ?? '');
  const [recipients, setRecipients] = useState(report?.recipients.map(({ email }) => email) ?? (me ? [me] : []));
  const [schedule, setSchedule] = useState(() => (report ? scheduleOf(report.cron) : DEFAULT_SCHEDULE));
  const [timeZone, setTimeZone] = useState(
    () => report?.timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone ?? 'UTC',
  );
  const [windowDays, setWindowDays] = useState(report?.windowDays ?? 7);
  const [attachCsv, setAttachCsv] = useState(report?.attachCsv ?? false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const dashboards = useQuery(() => listAll((page) => listDashboards(page)), []);
  const channels = useQuery(
    async () => (mayReadChannels ? listAll((page) => listNotificationChannelRecords(page)) : null),
    [mayReadChannels],
  );
  const members = useQuery(async () => (mayReadMembers ? listAllMembers() : null), [mayReadMembers]);

  const dashboardOptions = (dashboards.data?.results ?? []).filter((d) => d.publishedVersion != null).map(optionOf);
  const channelOptions = (channels.data?.results ?? []).filter((c) => c.channelType === SMTP && c.enabled).map(optionOf);
  // Only a member who can see the whole tenant is ever sent a report.
  const people = (members.data?.members ?? [])
    .filter((m) => m.enabled && !m.invitationPending && m.scope.length === 0)
    .map((m) => ({ value: m.email, label: m.email }));
  const recipientOptions = [me, ...recipients].reduce(withCurrent, people as ComboboxOption[]);

  const cron = cronOf(schedule);
  const ready =
    !!name.trim() && !!token.trim() && !!dashboard && !!channel.trim() && !!timeZone && cron !== null &&
    recipients.length > 0 && recipients.length <= MAX_RECIPIENTS;
  const loadError = dashboards.error ?? channels.error ?? members.error;
  const takesOver = report !== undefined && report.owner.toLowerCase() !== me.toLowerCase();

  const submit = async () => {
    if (!ready || cron === null || busy) return;
    setBusy(true);
    setError(null);
    try {
      await saveBoardReport({
        token: token.trim(),
        expectedUpdatedAt: report?.updatedAt ?? null,
        name: name.trim(),
        dashboardToken: dashboard,
        channelToken: channel.trim(),
        recipients,
        cron,
        timeZone,
        windowDays,
        // Every save renews consent or ends it, so a ticked box is sent each time; never false.
        ...(attachCsv ? { attachCsv: true } : {}),
      });
      onDone(name.trim());
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-4">
      {error && <ErrorBanner message={error} onDismiss={() => setError(null)} />}
      {loadError && <ErrorBanner message={loadError} />}
      {takesOver && <HintText size="md">{t('takeOverHint', { owner: report.owner })}</HintText>}
      {report?.pausedAt && <HintText size="md">{t('resumeHint')}</HintText>}
      <FormField label={t('common:colName')} htmlFor="br-name">
        <Input id="br-name" value={name} onChange={(e) => setName(e.target.value)} />
      </FormField>
      <IdField id="br-token" entityType={ENTITY} value={token} onChange={setToken} seed={name} locked={!!report} />
      <FormField label={t('colDashboard')} htmlFor="br-dashboard" description={t('dashboardHint')}>
        <Combobox
          id="br-dashboard"
          value={dashboard}
          onChange={setDashboard}
          allowClear={false}
          options={withCurrent(dashboardOptions, dashboard)}
        />
      </FormField>
      <FormField label={t('repeat')}>
        <SegmentedControl
          ariaLabel={t('repeat')}
          tone="joined"
          value={schedule.repeat}
          options={REPEATS.map((value) => ({ value, label: t(`repeat_${value}`) }))}
          onValueChange={(repeat) => {
            setSchedule({ ...schedule, repeat, cron: cronOf(schedule) ?? schedule.cron });
            if (repeat !== 'custom') setWindowDays(WINDOW_FOR[repeat]);
          }}
        />
      </FormField>
      {schedule.repeat === 'custom' ? (
        <FormField label={t('cron')} htmlFor="br-cron" description={t('cronHint')}>
          <Input
            id="br-cron"
            className="font-mono"
            value={schedule.cron}
            placeholder={CRON_PLACEHOLDER}
            onChange={(e) => setSchedule({ ...schedule, cron: e.target.value })}
          />
        </FormField>
      ) : (
        <FormField label={t('time')} htmlFor="br-time">
          <TimeField id="br-time" value={schedule.time} onChange={(time) => setSchedule((s) => ({ ...s, time }))} />
        </FormField>
      )}
      {schedule.repeat === 'weekly' && (
        <FormField label={t('weekdays')} htmlFor="br-weekdays">
          <MultiSelect
            id="br-weekdays"
            value={schedule.weekdays.map(String)}
            onChange={(days) => setSchedule({ ...schedule, weekdays: days.map(Number) })}
            options={WEEKDAYS.map((day) => ({ value: String(day), label: weekdayName(day, i18n.language) }))}
          />
        </FormField>
      )}
      {schedule.repeat === 'monthly' && (
        <FormField
          label={t('dayOfMonth')}
          htmlFor="br-day"
          description={schedule.dayOfMonth > 28 ? t('dayOfMonthHint') : undefined}
        >
          <Select
            id="br-day"
            value={String(schedule.dayOfMonth)}
            onChange={(day) => setSchedule({ ...schedule, dayOfMonth: Number(day) })}
          >
            {MONTH_DAYS.map((day) => (
              <SelectItem key={day} value={String(day)}>{day}</SelectItem>
            ))}
          </Select>
        </FormField>
      )}
      <FormField label={t('timeZone')} htmlFor="br-zone">
        <Combobox
          id="br-zone"
          value={timeZone}
          onChange={setTimeZone}
          allowClear={false}
          options={timeZoneChoices(timeZone).map((value) => ({ value }))}
        />
      </FormField>
      <FormField label={t('window')} htmlFor="br-window" description={t('windowHint')}>
        <Select id="br-window" value={String(windowDays)} onChange={(days) => setWindowDays(Number(days))}>
          {WINDOWS.map((days) => (
            <SelectItem key={days} value={String(days)}>{t('days', { count: days })}</SelectItem>
          ))}
        </Select>
      </FormField>
      <FormField label={t('channel')} htmlFor="br-channel" description={t(mayReadChannels ? 'channelHint' : 'channelTokenHint')}>
        {mayReadChannels ? (
          <Combobox
            id="br-channel"
            value={channel}
            onChange={setChannel}
            allowClear={false}
            emptyMessage={t('noChannels')}
            options={withCurrent(channelOptions, channel)}
          />
        ) : (
          <Input id="br-channel" value={channel} onChange={(e) => setChannel(e.target.value)} />
        )}
      </FormField>
      <div data-shot-pii>
        <FormField
          label={t('recipients')}
          htmlFor="br-recipients"
          description={mayReadMembers ? t('recipientsHint', { max: MAX_RECIPIENTS }) : t('recipientsSelfHint')}
        >
          <MultiSelect id="br-recipients" value={recipients} onChange={setRecipients} options={recipientOptions} />
        </FormField>
      </div>
      {csvOffered ? (
        <CheckboxField id="br-csv" label={t('attachCsv')} hint={t('attachCsvHint')} checked={attachCsv} onChange={setAttachCsv} />
      ) : (
        report && <HintText size="md">{t('csvUpgradingHint')}</HintText>
      )}
      <HintText size="md">{t('rightsHint')}</HintText>
      <Button onClick={submit} loading={busy} disabled={busy || !ready}>
        {t(report ? 'common:saveChanges' : 'create')}
      </Button>
    </div>
  );
}
