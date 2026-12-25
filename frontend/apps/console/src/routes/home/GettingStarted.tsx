// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Check, Circle, ChevronRight } from 'lucide-react';
import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { SectionPanel } from '@/components/ui/section-panel';
import type { DashboardListItem } from '@/lib/api/dashboard-list';
import { listDeviceTypes, type Device } from '@/lib/api/device-management';
import { listEvents } from '@/lib/api/event-management';
import { useQuery, type QueryState } from '@/lib/hooks/use-query';
import '@/i18n/lazy/home';
import { dashboardPath } from './Panels';
import { FIRST_PAGE, readPanel } from './queries';

// The measurement event ordinal from EventSearchCriteria. A one-row search is enough
// to prove a reading was stored. As with event history, an empty result is retention-bound.
const MEASUREMENT_EVENT = 2;

export function GettingStarted({
  device, canManageDevices, canReadEvents, canReadDashboards, canManageDashboards, dashboards, children,
}: {
  device?: Device;
  canManageDevices: boolean;
  canReadEvents: boolean;
  canReadDashboards: boolean;
  canManageDashboards: boolean;
  dashboards: QueryState<DashboardListItem[] | null>;
  children?: ReactNode;
}) {
  const { t } = useTranslation('home');
  const types = useQuery(() => readPanel(() => listDeviceTypes(FIRST_PAGE)));
  const token = device?.token;
  const readings = useQuery(() => token && canReadEvents
    ? readPanel(() => listEvents({ ...FIRST_PAGE, deviceToken: token, eventTypes: [MEASUREMENT_EVENT] }))
    : Promise.resolve(null), [], [token, canReadEvents]);
  const hasType = !!types.current?.results.length;
  const hasReading = !!readings.current?.results.length;
  const dashboard = dashboards.current?.[0];

  // Once the first device has stored a reading and a dashboard is available,
  // the overview's dashboard links provide the last action directly.
  if (device && hasReading && dashboard) return null;
  if (device && !canManageDevices && !canManageDashboards) return null;
  const steps = [
    types.current !== null && {
      label: t('typeStep'),
      description: t('typeDescription'),
      status: types.loading ? t('checking') : types.error ? t('unknown') : hasType ? t('done') : t('toDo'),
      done: hasType,
      link: canManageDevices && !hasType ? { to: '/device-types', label: t('goToTypes') } : undefined,
    },
    {
      label: t('deviceStep'),
      description: t('deviceDescription'),
      status: device ? t('done') : t('toDo'),
      done: !!device,
      link: canManageDevices && !device ? { to: '/devices', label: t('goToDevices') } : undefined,
    },
    (canReadEvents || canManageDevices) && {
      label: t('readingStep'),
      description: t('readingDescription'),
      status: !device ? t('addDeviceFirst') : !canReadEvents || readings.error || readings.current === null ? t('unknown')
        : readings.loading ? t('checking') : hasReading ? t('done') : t('noStoredReading'),
      done: hasReading,
      link: token && canManageDevices && !hasReading
        ? { to: `/devices/${encodeURIComponent(token)}?tab=connect`, label: t('sendData') } : undefined,
    },
    canReadDashboards && dashboards.current !== null && {
      label: t('dashboardStep'),
      description: t('dashboardDescription'),
      status: dashboards.loading ? t('checking') : dashboard ? t('readyToOpen')
        : dashboards.error || !canManageDashboards ? t('unknown') : t('noDashboardYet'),
      done: false,
      link: dashboard ? { to: dashboardPath(dashboard.token), label: t('openDashboard') }
        : canManageDashboards ? { to: '/dashboards', label: t('allDashboards') } : undefined,
    },
  ];

  return (
    <SectionPanel title={t('gettingStarted')} description={t('gettingStartedDescription')} className="max-w-3xl p-4 sm:p-6">
      {children}
      <ol className="divide-y divide-border border-y border-border">
        {steps.map((step) => step && (
          <li key={step.label} className="grid grid-cols-[auto_minmax(0,1fr)] items-start gap-x-3 gap-y-2 py-4 sm:grid-cols-[auto_minmax(0,1fr)_auto] sm:items-center">
            <span className="mt-0.5 flex size-8 items-center justify-center rounded-full bg-muted">
              {step.done
                ? <Check aria-hidden className="size-4 text-success" />
                : <Circle aria-hidden className="size-3 text-muted-foreground" />}
            </span>
            <div className="space-y-1">
              <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                <h3 className="text-sm font-semibold">{step.label}</h3>
                <Badge variant={step.done ? 'success' : 'outline'}>{step.status}</Badge>
              </div>
              <p className="text-sm text-muted-foreground">{step.description}</p>
            </div>
            {step.link && (
              <Button asChild variant="outline" size="sm" className="col-start-2 justify-self-start whitespace-normal sm:col-start-3">
                <Link to={step.link.to}>{step.link.label}<ChevronRight aria-hidden /></Link>
              </Button>
            )}
          </li>
        ))}
      </ol>
    </SectionPanel>
  );
}
