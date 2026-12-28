// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react';
import { Check, Minus, TriangleAlert, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import '@/i18n/lazy/devices';
import '@/i18n/lazy/deviceSilence';
import '@/i18n/lazy/ingestFailures';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { useStale } from '@/components/ui/query-boundary';
import { SectionPanel } from '@/components/ui/section-panel';
import { listDeviceCredentials, type DeviceCredential } from '@/lib/api/credentials';
import type { DeviceDetail } from '@/lib/api/device-management';
import type { DeviceState, DroppedMeasurement, LatestMeasurements } from '@/lib/api/device-state';
import { getFailedEventCount, listFailedEvents } from '@/lib/api/ingest-failures';
import { presenceKind } from '@/lib/presence';
import { recordName } from '@/lib/record-name';
import { mayWrite } from '@/lib/scope';
import type { QueryState } from '@/lib/hooks/use-query';
import { cn, formatTime } from '@/lib/utils';
import type { DeviceSectionId } from './DeviceSection';
import { OVERVIEW_REFRESH_MS, relativeTime, useOverviewQuery, type OverviewQuery } from './device-overview-data';

const HOUR_MS = 3600_000;
const DAY_MS = 24 * HOUR_MS;
// How long the platform keeps rejected events unless an operator changed it.
const KEPT_DAYS = 7;
// How long the platform waits before it calls a device without a connection signal offline.
const QUIET_MS = 10 * 60_000;
const TAB = { credentials: 'credentials', connect: 'connect', connectivity: 'connectivity' } as const;

type Verdict = 'ok' | 'problem' | 'possible' | 'unchecked';
/** `gap`: the check has no current answer, because it is still being read or could not be. */
interface Step { id: string; verdict: Verdict; detail: string; fix?: ReactNode; gap?: 'reading' | 'missed' }

const ICON = {
  ok: <Check size={16} className="text-success" aria-hidden />,
  problem: <X size={16} className="text-destructive" aria-hidden />,
  possible: <TriangleAlert size={16} className="text-warning" aria-hidden />,
  unchecked: <Minus size={16} className="text-muted-foreground" aria-hidden />,
};

const at = (time: string | null | undefined) => (time ? Date.parse(time) : NaN);
const usable = (c: DeviceCredential, now: number) =>
  c.enabled && c.certificate?.trustAnchor?.enabled !== false &&
  !(at(c.expiresAt) <= now) && !(at(c.certificate?.notAfter) <= now);

/**
 * The path of a reading from the device to the store, up to the first thing that is wrong. Shown only
 * while the device is silent. It decides nothing the platform has not recorded: a check that cannot be
 * made says so and why.
 */
export function DeviceSilence({ device, deviceQuery, presence, readings, dropped, openTab }: {
  device: DeviceDetail;
  /** The read `device` came from. */
  deviceQuery: QueryState<unknown>;
  /** Its value is null when the device has never reported. */
  presence: OverviewQuery<DeviceState | null>;
  readings: OverviewQuery<LatestMeasurements>;
  dropped: OverviewQuery<DroppedMeasurement[]>;
  openTab: (tab: DeviceSectionId) => void;
}) {
  const { t, i18n } = useTranslation(['deviceSilence', 'devices', 'ingestFailures', 'common']);
  const { claims } = useAuth();
  // Credentials and refused events are both served to device:write only.
  const canWrite = mayWrite(claims, 'device:write');
  const now = Date.now();
  const state = presence.data?.value ?? null;
  const kind = presenceKind(state);
  // Not the last activity: a connection moves that without a reading. 0 when none is stored.
  const lastReading = (readings.data?.value.readings ?? []).reduce((last, r) => Math.max(last, at(r.occurredTime) || 0), 0);
  // It may send only positions, say. Its rejected events are in the notice above the tabs.
  const worksWithoutReadings = !lastReading && !readings.error && now - at(state?.lastActivityTime) < QUIET_MS;
  const candidate = !worksWithoutReadings && (kind !== 'online' || (!!readings.data && !(now - lastReading < QUIET_MS)));

  const credentials = useOverviewQuery(device.token, candidate && canWrite && !device.gateway,
    () => listDeviceCredentials(device.token), OVERVIEW_REFRESH_MS);
  // Never from before this device was created: a deleted device may have held the same ID.
  const refused = useOverviewQuery(device.token, candidate && canWrite && !!readings.data, async () => {
    const kept = Date.now() - KEPT_DAYS * DAY_MS;
    const from = Math.max(lastReading ? Math.max(lastReading, kept) : Date.now() - DAY_MS, at(device.createdAt) || 0);
    const since = new Date(from).toISOString();
    // The list folds repeats into one record; the count does not.
    const [count, newest] = await Promise.all([
      getFailedEventCount(device.token, since),
      listFailedEvents({ pageNumber: 1, pageSize: 1, deviceToken: device.token, since }),
    ]);
    const period = !lastReading ? 'Day' : lastReading < kept ? 'Days' : '';
    return { count, reason: newest.results[0]?.reason ?? 'UNKNOWN', lastReading, from, period };
  }, OVERVIEW_REFRESH_MS, lastReading);
  const reads = [deviceQuery, presence, readings, dropped, credentials, refused];
  const stale = {
    device: useStale(deviceQuery), presence: useStale(presence), readings: useStale(readings),
    dropped: useStale(dropped), credentials: useStale(credentials), refused: useStale(refused),
  };

  // A connected device that reports seldom is not silent. One whose events are refused is.
  if (!candidate || (kind === 'online' && !refused.data?.value.count)) return null;

  const tab = (value: DeviceSectionId, label: string) => (
    <Button variant="link" size="sm" className="h-auto p-0" onClick={() => openTab(value)}>{label}</Button>
  );
  const unread = (query: QueryState<unknown>, allowed = true): Omit<Step, 'id'> => {
    const reading = allowed && query.loading;
    return {
      verdict: 'unchecked', gap: reading ? 'reading' : 'missed',
      detail: t(reading ? 'checking' : allowed && query.error ? 'unreadable' : 'noPermission'),
    };
  };

  const credential = (): Omit<Step, 'id'> => {
    if (device.gateway) {
      return {
        verdict: 'unchecked', detail: t('credentialGateway', { name: recordName(device.gateway) }),
        fix: <Link className="text-sm font-medium text-primary hover:underline" to={`/devices/${encodeURIComponent(device.gateway.token)}`}>{t('openGateway')}</Link>,
      };
    }
    const list = credentials.data?.value;
    if (!list || stale.credentials) return unread(credentials, canWrite);
    const good = list.filter((c) => usable(c, now));
    if (good.length > 0) {
      return { verdict: 'ok', detail: [...new Set(good.map((c) => t(`devices:credentialType_${c.credentialType}`)))].join(', ') };
    }
    // A device behind an integration is known by its alias; the integration holds the credential.
    if (list.length === 0 && device.aliases?.length) return { verdict: 'unchecked', detail: t('credentialAlias') };
    // Not proof: an integration may send for it, or the instance may not ask for a credential.
    return { verdict: 'possible', detail: t(list.length === 0 ? 'credentialNone' : 'credentialUnusable'), fix: tab(TAB.credentials, t('openCredentials')) };
  };

  const accepted = (): Omit<Step, 'id'> => {
    if (!canWrite || (readings.data && !stale.readings)) {
      // An answer for an earlier reading says nothing about the time since this one.
      if (!refused.data || stale.refused || refused.data.value.lastReading !== lastReading) return unread(refused, canWrite);
      const { count, reason, from, period } = refused.data.value;
      if (count === 0) return { verdict: 'ok', detail: t(`acceptedYes${period}`, { days: KEPT_DAYS }) };
      // The list offers fixed ranges: a day where that holds the whole period with an hour to spare, else a week.
      const range = from > now - DAY_MS + HOUR_MS ? 24 : KEPT_DAYS * 24;
      return {
        verdict: 'problem',
        detail: t(`acceptedNo${period}`, { count, days: KEPT_DAYS, reason: t(`ingestFailures:reason_${reason}`) }),
        fix: <Link className="text-sm font-medium text-primary hover:underline" to={`/ingest-failures?device=${encodeURIComponent(device.token)}&range=${range}`}>{t('openRefused')}</Link>,
      };
    }
    return unread(readings);
  };

  const keys = (): Omit<Step, 'id'> => {
    if (!state?.lastActivityTime) return { verdict: 'unchecked', detail: t('keysNoEvent') };
    if (!dropped.data || stale.dropped) return unread(dropped);
    if (!readings.data || stale.readings) return unread(readings);
    // The record keeps old keys. One discarded before the last stored reading did not cause the silence.
    const count = dropped.data.value.filter((d) => at(d.lastTime) > lastReading).length;
    if (count === 0) return { verdict: 'ok', detail: t(lastReading ? 'keysYes' : 'keysYesNever') };
    return { verdict: 'problem', detail: t('keysNo', { count }), fix: tab(TAB.connectivity, t('openKeys')) };
  };

  const all: Step[] = [
    stale.device ? { id: 'enabled', ...unread(deviceQuery) }
      : device.enabled ? { id: 'enabled', verdict: 'ok', detail: t('enabledYes') }
      : { id: 'enabled', verdict: 'problem', detail: t('enabledNo') },
    { id: 'credential', ...credential() },
    stale.presence ? { id: 'connected', ...unread(presence) }
      : kind === 'online' ? { id: 'connected', verdict: 'ok', detail: t('connectedSince', { time: formatTime(state?.lastConnectTime) }) }
      : kind === 'disconnected' ? { id: 'connected', verdict: 'problem', detail: t('connectedNo', { time: formatTime(state?.lastDisconnectTime) }) }
      : { id: 'connected', verdict: 'unchecked', detail: t(state ? 'connectedUnknown' : 'connectedNever') },
    { id: 'accepted', ...accepted() },
    { id: 'keys', ...keys() },
  ];
  const stop = all.findIndex(({ verdict }) => verdict === 'problem');
  const steps = all.map((step, i): Step => (stop >= 0 && i > stop ? { id: step.id, verdict: 'unchecked', detail: t('afterProblem') } : step));
  const clear = !steps.some(({ gap, verdict }) => gap === 'reading' || verdict === 'problem' || verdict === 'possible');
  // Never the whole path: a connected device without rejected events does not get this panel. Next to a finding, only what could not be read is worth naming.
  const missed = steps.filter(({ gap, verdict }) => gap === 'missed' || (clear && verdict === 'unchecked'));
  const failed = reads.filter(({ error }) => error);

  return (
    <SectionPanel
      className="mb-4 min-w-0 p-4 sm:p-5"
      title={t('title')}
      description={lastReading ? t('since', { time: relativeTime(new Date(lastReading).toISOString(), now, i18n.resolvedLanguage ?? 'en') }) : readings.data ? t('never') : undefined}
    >
      <ol className="divide-y divide-border" data-shot="device-silence">
        {steps.map(({ id, verdict, detail, fix }) => (
          <li key={id} className="flex items-start gap-3 py-2.5 first:pt-0 last:pb-0">
            <span className="mt-0.5 shrink-0">{ICON[verdict]}</span>
            <div className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-x-4 gap-y-1">
              <div className="min-w-0 wrap-anywhere text-sm">
                <p className={cn('font-medium', verdict === 'unchecked' && 'text-muted-foreground')}>{t(`${id}_${verdict}`)}</p>
                <p className="text-muted-foreground">{detail}</p>
              </div>
              {fix}
            </div>
          </li>
        ))}
      </ol>
      {(clear || missed.length > 0) && (
        <p className="mt-3 border-t border-border pt-3 text-sm">
          {clear && t('nothingWrong')}{' '}
          {missed.length > 0 && t('notAll', { checks: missed.map(({ id }) => t(`${id}_unchecked`)).join(', ') })}{' '}
          {missed.length > 0 && failed.length > 0 && (
            <Button variant="link" size="sm" className="h-auto p-0" onClick={() => failed.forEach(({ refetch }) => refetch())}>{t('common:retry')}</Button>
          )}{' '}
          {clear && canWrite && tab(TAB.connect, t('openConnect'))}
        </p>
      )}
    </SectionPanel>
  );
}
