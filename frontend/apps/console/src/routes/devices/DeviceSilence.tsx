// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react';
import { Check, Minus, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import '@/i18n/lazy/deviceSilence';
import '@/i18n/lazy/ingestFailures';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { SectionPanel } from '@/components/ui/section-panel';
import { listDeviceCredentials, type DeviceCredential } from '@/lib/api/credentials';
import type { DeviceDetail } from '@/lib/api/device-management';
import type { DeviceState, DroppedMeasurement } from '@/lib/api/device-state';
import { listFailedEvents } from '@/lib/api/ingest-failures';
import { presenceKind } from '@/lib/presence';
import { recordName } from '@/lib/record-name';
import { mayWrite } from '@/lib/scope';
import { cn, formatTime } from '@/lib/utils';
import type { DeviceSectionId } from './DeviceSection';
import { OVERVIEW_REFRESH_MS, relativeTime, useOverviewQuery } from './device-overview-data';

const DAY_MS = 24 * 3600_000;
// How long the platform waits before it calls a device without a connection signal offline.
const QUIET_MS = 10 * 60_000;
const TAB = { credentials: 'credentials', connect: 'connect', connectivity: 'connectivity' } as const;

type Verdict = 'ok' | 'problem' | 'unchecked';
interface Step { id: string; verdict: Verdict; detail: string; fix?: ReactNode }

const ICON = {
  ok: <Check size={16} className="text-success" aria-hidden />,
  problem: <X size={16} className="text-destructive" aria-hidden />,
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
export function DeviceSilence({ device, state, dropped, openTab }: {
  device: DeviceDetail;
  /** Null when the device has never reported. */
  state: DeviceState | null;
  dropped: DroppedMeasurement[] | null | undefined;
  openTab: (tab: DeviceSectionId) => void;
}) {
  const { t, i18n } = useTranslation(['deviceSilence', 'devices', 'ingestFailures']);
  const { claims } = useAuth();
  // Credentials and refused events are both served to device:write only.
  const canWrite = mayWrite(claims, 'device:write');
  const now = Date.now();
  const kind = presenceKind(state);
  const last = state?.lastActivityTime ?? null;
  const quiet = !(now - at(last) < QUIET_MS);
  const candidate = kind !== 'online' || quiet;

  const credentials = useOverviewQuery(device.token, candidate && canWrite && !device.gateway,
    () => listDeviceCredentials(device.token), OVERVIEW_REFRESH_MS);
  // Only since the last accepted report, and never from before this device was created: a deleted
  // device may have held the same ID.
  const refused = useOverviewQuery(device.token, candidate && canWrite, () => {
    const since = Math.max(Date.now() - DAY_MS, at(last) || 0, at(device.createdAt) || 0);
    return listFailedEvents({ pageNumber: 1, pageSize: 1, deviceToken: device.token, since: new Date(since).toISOString() });
  }, OVERVIEW_REFRESH_MS);
  const refusedCount = refused.data?.value.pagination.totalRecords ?? 0;

  // A connected device that reports seldom is not silent. One whose events are refused is.
  if (!candidate || (kind === 'online' && refusedCount === 0)) return null;

  const tab = (value: DeviceSectionId, label: string) => (
    <Button variant="link" size="sm" className="h-auto p-0" onClick={() => openTab(value)}>{label}</Button>
  );
  const unread = (query: { loading: boolean }) => t(!canWrite ? 'noPermission' : query.loading ? 'checking' : 'unreadable');

  const credential = (): Omit<Step, 'id'> => {
    if (device.gateway) {
      return {
        verdict: 'unchecked', detail: t('credentialGateway', { name: recordName(device.gateway) }),
        fix: <Link className="text-sm font-medium text-primary hover:underline" to={`/devices/${encodeURIComponent(device.gateway.token)}`}>{t('openGateway')}</Link>,
      };
    }
    const list = credentials.data?.value;
    if (!list) return { verdict: 'unchecked', detail: unread(credentials) };
    const good = list.filter((c) => usable(c, now));
    if (good.length > 0) {
      return { verdict: 'ok', detail: [...new Set(good.map((c) => t(`devices:credentialType_${c.credentialType}`)))].join(', ') };
    }
    // A device behind an integration is known by its alias; the integration holds the credential.
    if (list.length === 0 && device.aliases?.length) return { verdict: 'unchecked', detail: t('credentialAlias') };
    return { verdict: 'problem', detail: t(list.length === 0 ? 'credentialNone' : 'credentialUnusable'), fix: tab(TAB.credentials, t('openCredentials')) };
  };

  const all: Step[] = [
    device.enabled ? { id: 'enabled', verdict: 'ok', detail: t('enabledYes') }
      : { id: 'enabled', verdict: 'problem', detail: t('enabledNo') },
    { id: 'credential', ...credential() },
    kind === 'online' ? { id: 'connected', verdict: 'ok', detail: t('connectedSince', { time: formatTime(state?.lastConnectTime) }) }
      : kind === 'disconnected' ? { id: 'connected', verdict: 'problem', detail: t('connectedNo', { time: formatTime(state?.lastDisconnectTime) }) }
      : { id: 'connected', verdict: 'unchecked', detail: t(state ? 'connectedUnknown' : 'connectedNever') },
    !refused.data ? { id: 'accepted', verdict: 'unchecked', detail: unread(refused) }
      : refusedCount === 0 ? { id: 'accepted', verdict: 'ok', detail: t('acceptedYes') }
      : {
          id: 'accepted', verdict: 'problem',
          detail: t('acceptedNo', { count: refusedCount, reason: t(`ingestFailures:reason_${refused.data.value.results[0]?.reason ?? 'UNKNOWN'}`) }),
          fix: <Link className="text-sm font-medium text-primary hover:underline" to={`/ingest-failures?device=${encodeURIComponent(device.token)}`}>{t('openRefused')}</Link>,
        },
    !last ? { id: 'keys', verdict: 'unchecked', detail: t('keysNoEvent') }
      : !Array.isArray(dropped) ? { id: 'keys', verdict: 'unchecked', detail: t('unreadable') }
      : dropped.length === 0 ? { id: 'keys', verdict: 'ok', detail: t('keysYes') }
      : { id: 'keys', verdict: 'problem', detail: t('keysNo', { count: dropped.length }), fix: tab(TAB.connectivity, t('openKeys')) },
  ];
  const stop = all.findIndex(({ verdict }) => verdict === 'problem');
  const steps = all.map((step, i): Step => (stop >= 0 && i > stop ? { id: step.id, verdict: 'unchecked', detail: t('afterProblem') } : step));

  return (
    <SectionPanel
      className="mb-4 min-w-0 p-4 sm:p-5"
      title={t('title')}
      description={last ? t('since', { time: relativeTime(last, now, i18n.resolvedLanguage ?? 'en') }) : t('never')}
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
      {stop < 0 && ![credentials, refused].some((q) => q.loading && !q.data) && (
        <p className="mt-3 border-t border-border pt-3 text-sm">
          {t('nothingWrong')} {canWrite && tab(TAB.connect, t('openConnect'))}
        </p>
      )}
    </SectionPanel>
  );
}
