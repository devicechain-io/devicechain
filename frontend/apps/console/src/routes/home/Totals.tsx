// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { listAlarms } from '@/lib/api/alarms';
import { listDevices } from '@/lib/api/device-management';
import { countDeviceStates } from '@/lib/api/device-state';
import { formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { AlarmSeverityBadge } from '@/routes/alarms/badges';
import '@/i18n/lazy/home';
import { FIRST_PAGE, readPanel } from './queries';

// Highest first, the order the alarm list ramps in.
const SEVERITIES = [
  ['CRITICAL', 'sevCritical'], ['MAJOR', 'sevMajor'], ['MINOR', 'sevMinor'],
  ['WARNING', 'sevWarning'], ['INDETERMINATE', 'sevIndeterminate'],
] as const;

const tileClass =
  'flex min-h-11 items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm transition-colors hover:border-primary/50 hover:bg-muted/40 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring';

/** One total. `null` is a count the service refused (the tile is not shown); `undefined` is unknown or loading. */
function Tile({ to, label, count, badge }: { to: string; label: string; count: number | null | undefined; badge?: ReactNode }) {
  if (count === null) return null;
  const text = count === undefined ? '—' : formatNumber(count);
  return (
    <li>
      <Link to={to} className={tileClass}>
        {badge ?? <span className="text-muted-foreground">{label}</span>}{' '}
        <span className="font-semibold tabular-nums text-foreground">{text}</span>
      </Link>
    </li>
  );
}

function SeverityTile({ severity, labelKey }: { severity: string; labelKey: string }) {
  const { t } = useTranslation('alarms');
  const query = useQuery(() => readPanel(() => listAlarms({ pageNumber: 1, pageSize: 1, state: 'ACTIVE', severity })), [], [severity]);
  const count = query.current === null ? null : query.current?.pagination.totalRecords ?? undefined;
  return (
    <Tile to={`/alarms?state=ACTIVE&severity=${severity}`} label={t(labelKey)} count={count}
      badge={<AlarmSeverityBadge severity={severity} />} />
  );
}

function ConnectivityTile({ active, label }: { active: boolean; label: string }) {
  const query = useQuery(() => readPanel(() => countDeviceStates(active)), [], [active]);
  const count = query.current;
  return <Tile to={`/devices?presence=${active ? 'online' : 'offline'}`} label={label} count={count} />;
}

/**
 * The tenant's totals in one compact row: devices, online and offline, and active alarms by
 * severity, each linking to its list. Every tile loads and fails on its own; a service refusal
 * hides the tile, a failed read shows a dash, never a zero.
 */
export function Totals({ canReadDevices, canReadState, canReadAlarms }: {
  canReadDevices: boolean;
  canReadState: boolean;
  canReadAlarms: boolean;
}) {
  const { t } = useTranslation('home');
  const devices = useQuery(() => canReadDevices ? readPanel(() => listDevices(FIRST_PAGE)) : Promise.resolve(null), [], [canReadDevices]);
  if (!canReadDevices && !canReadState && !canReadAlarms) return null;
  const deviceCount = devices.current === null ? null : devices.current?.pagination.totalRecords ?? undefined;
  return (
    <nav aria-label={t('totals')}>
      <ul className="flex flex-wrap items-center gap-2">
        {canReadDevices && <Tile to="/devices" label={t('devicesTotal')} count={deviceCount} />}
        {canReadState && <ConnectivityTile active label={t('devicesOnline')} />}
        {canReadState && <ConnectivityTile active={false} label={t('devicesOffline')} />}
        {canReadAlarms && SEVERITIES.map(([severity, labelKey]) => <SeverityTile key={severity} severity={severity} labelKey={labelKey} />)}
      </ul>
    </nav>
  );
}
