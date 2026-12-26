// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/devices';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { CopyToken } from '@/components/ui/copy-token';
import { TypeCapsule, appearanceOf } from '@/components/TypeCapsule';
import { getArea } from '@/lib/api/areas';
import { getCustomerNames } from '@/lib/api/customers';
import type { DeviceDetail } from '@/lib/api/device-management';
import type { DeviceState } from '@/lib/api/device-state';
import { isForbiddenError } from '@/lib/api/errors';
import { listDeviceAssignments } from '@/lib/api/relationships';
import { presenceKind } from '@/lib/presence';
import { formatTime } from '@/lib/utils';

export async function getOverviewAssignments(token: string, canReadArea: boolean, canReadCustomer: boolean) {
  const edges = await listDeviceAssignments(token);
  const targets = (type: string) => [...new Set(edges.flatMap((edge) =>
    edge.targetType === type && edge.target?.token ? [edge.target.token] : [],
  ))].slice(0, 2);
  const areas = canReadArea ? targets('area') : [];
  const customers = canReadCustomer ? targets('customer') : [];
  const [areaNames, customerNames] = await Promise.all([
    Promise.all(areas.map(async (area) => {
      try {
        return (await getArea(area))?.name || area;
      } catch (err) {
        if (!isForbiddenError(err)) throw err;
        return null;
      }
    })),
    getCustomerNames(customers).then((names) => customers.map((customer) => names[customer] || customer))
      .catch((err: unknown) => {
        if (!isForbiddenError(err)) throw err;
        return [];
      }),
  ]);
  return { areas: areaNames.filter((name) => name !== null), customers: customerNames };
}

export function DeviceOverviewHeader({
  device, state, stateKnown, stateUnavailable, areas, customers, actions,
}: {
  device: DeviceDetail;
  state: DeviceState | null;
  stateKnown: boolean;
  stateUnavailable: boolean;
  areas: string[];
  customers: string[];
  actions: ReactNode;
}) {
  const { t } = useTranslation('devices');
  const kind = presenceKind(state);
  const since = kind === 'online' ? state?.lastConnectTime : state?.lastDisconnectTime;
  const status = kind === 'online' ? t('online')
    : kind === 'disconnected' ? t('disconnected')
    : kind === 'quiet' ? t('offline')
    : t('overviewUnknownStatus');
  const name = device.name || device.token;

  return (
    <div className="flex min-w-0 flex-wrap items-start justify-between gap-x-6 gap-y-3">
      <div className="min-w-0 flex-1 basis-[24rem] space-y-2">
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
          <h1 className="min-w-0 wrap-anywhere text-2xl leading-tight font-bold tracking-tight">{name}</h1>
          {device.name && device.name !== device.token && <CopyToken value={device.token} />}
        </div>
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <TypeCapsule appearance={appearanceOf(device.deviceType)} />
          {(stateKnown || stateUnavailable) && (
            <Badge
              variant={kind === 'online' ? 'success' : kind === 'quiet' ? 'warning' : 'outline'}
              className="gap-1"
              tooltip={kind === 'quiet' ? t('quietPresenceBody') : undefined}
            >
              {status}
              {since && <span className="font-normal"> · {t('overviewSince', { time: formatTime(since) })}</span>}
            </Badge>
          )}
          {!device.enabled && (
            <Badge variant="warning" tooltip={device.disabledAt ? t('disabledSince', { time: formatTime(device.disabledAt) }) : undefined}>
              {t('deviceDisabledBadge')}
            </Badge>
          )}
          {device.gateway && (
            <Badge variant="secondary" tooltip={device.gateway.name ?? undefined}>{t('viaGatewayBadge', { token: device.gateway.token })}</Badge>
          )}
        </div>
        <dl className="flex flex-wrap gap-x-5 gap-y-1 text-sm">
          {(stateKnown || stateUnavailable) && (
            <div className="flex flex-wrap gap-x-2">
              <dt className="text-muted-foreground">{t('overviewLastReport')}</dt>
              <dd>{stateUnavailable ? t('overviewUnknown') : state?.lastActivityTime
                ? <time dateTime={state.lastActivityTime}>{formatTime(state.lastActivityTime)}</time>
                : t('overviewNoReport')}</dd>
            </div>
          )}
          {customers.length > 0 && (
            <div className="flex min-w-0 flex-wrap gap-x-2">
              <dt className="text-muted-foreground">{t('targetTypeCustomer')}</dt>
              <dd className="wrap-anywhere">{customers.join(', ')}</dd>
            </div>
          )}
          {areas.length > 0 && (
            <div className="flex min-w-0 flex-wrap gap-x-2">
              <dt className="text-muted-foreground">{t('targetTypeArea')}</dt>
              <dd className="wrap-anywhere">{areas.join(', ')}</dd>
            </div>
          )}
        </dl>
      </div>
      <div className="flex min-w-0 flex-wrap items-center gap-2 max-sm:[&_button]:px-2">{actions}</div>
    </div>
  );
}
