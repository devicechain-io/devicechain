// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { hasAuthority, isScoped } from '@devicechain/client';
import { Suspense, useCallback } from 'react';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { useTranslation } from 'react-i18next';
import { useAuth } from '@/auth/AuthProvider';
import { useCurrentUser } from '@/auth/CurrentUserProvider';
import { LoadingState } from '@/components/ui/loading-state';
import { PageShell } from '@/components/ui/page-shell';
import { getAgentApprovalAccess } from '@/lib/api/agent-policy';
import { listDashboards } from '@/lib/api/dashboard-list';
import { listDevices } from '@/lib/api/device-management';
import { AREA, useAreaStatus, useFunctionalAreaStatus } from '@/lib/capabilities';
import { useQuery } from '@/lib/hooks/use-query';
import { COMMAND_PROPOSAL_AREA } from '@/lib/proposal-areas';
import { mayWrite } from '@/lib/scope';
import { useUpdateAccess } from '@/lib/updateAuthority';
import '@/i18n/lazy/home';
import { GettingStarted } from './home/GettingStarted';
import { AlarmsPanel, ApprovalsPanel, BulkChangesPanel, DashboardsPanel, DisconnectsPanel, PanelNote, RolloutsPanel } from './home/Panels';
import { Totals } from './home/Totals';
import { HOME_ROWS, readPanel } from './home/queries';

const homeBody = 'w-full max-w-7xl space-y-4 px-4 sm:px-6';
const attentionGrid = 'grid items-start gap-4 min-[960px]:grid-cols-[repeat(auto-fit,minmax(min(100%,18rem),1fr))]';
const workGrid = 'grid gap-4 sm:grid-cols-[repeat(auto-fit,minmax(min(100%,16rem),1fr))]';
const alarmProposalArea = 'device-management';
const DemoPanel = lazy(() => import('./home/demo/DemoPanel'));

export default function Home() {
  const { t } = useTranslation(['home', 'common']);
  const { claims } = useAuth();
  const user = useCurrentUser();
  const scoped = isScoped(claims);
  const canReadDevices = hasAuthority(claims, 'device:read');
  const canReadAlarms = hasAuthority(claims, 'alarm:read');
  const canReadEvents = hasAuthority(claims, 'event:read');
  const canReadState = hasAuthority(claims, 'state:read');
  const canReadDashboards = hasAuthority(claims, 'dashboard:read');
  const canManageDevices = mayWrite(claims, 'device:write');
  const canManageDashboards = mayWrite(claims, 'dashboard:write');
  const updates = useUpdateAccess();
  const commandArea = useAreaStatus(AREA.commandDelivery);
  const demoDeviceArea = useFunctionalAreaStatus('device-management');
  const demoSourcesArea = useFunctionalAreaStatus('event-sources');
  const demoEventArea = useFunctionalAreaStatus('event-management');
  const demoProcessingArea = useFunctionalAreaStatus('event-processing');
  const demoDashboardArea = useFunctionalAreaStatus('dashboard-management');
  const canRunDemo = canReadDevices && canReadAlarms && canReadEvents && canReadDashboards &&
    canManageDevices && canManageDashboards && !claims?.agentOrigin &&
    [demoDeviceArea, demoSourcesArea, demoEventArea, demoProcessingArea, demoDashboardArea].every((area) => area === 'available');
  const canReviewAlarms = !scoped && canReadAlarms && hasAuthority(claims, 'alarm:write');
  const canReviewCommands = !scoped && commandArea === 'available' &&
    hasAuthority(claims, 'command:read') && hasAuthority(claims, 'command:write');
  const checkRegistry = canReadDevices && !scoped;
  const devices = useQuery(() => checkRegistry
    ? readPanel(() => listDevices({ pageNumber: 1, pageSize: 2 }))
    : Promise.resolve(null), [checkRegistry], [claims?.tenant]);
  const registry = devices.current?.results;
  const empty = registry?.length === 0;
  const showSetup = empty || (devices.loading && devices.data?.results.length === 0);
  const firstDevice = registry?.length === 1 ? registry[0] : undefined;
  const dashboards = useQuery(() => canReadDashboards
    ? readPanel(async () => {
      const { results } = await listDashboards({ pageNumber: 1, pageSize: HOME_ROWS });
      return canManageDashboards ? results : results.filter((row) => row.publishedVersion != null);
    })
    : Promise.resolve(null), [], [canReadDashboards, canManageDashboards]);
  const checkingRegistry = checkRegistry && devices.loading && devices.data === null;
  const checkApprovals = !checkingRegistry && !empty && (canReviewAlarms || canReviewCommands);
  const approvalAccess = useQuery(() => checkApprovals ? readPanel(getAgentApprovalAccess) : Promise.resolve(null),
    [], [checkApprovals]);
  const username = claims?.username;
  const approvalsEnabled = !!approvalAccess.current?.instanceEnabled;
  const showAlarmApprovals = approvalsEnabled && canReviewAlarms && approvalAccess.current?.canApprove;
  const showCommandApprovals = approvalsEnabled && canReviewCommands;
  const showBulk = canReadDevices && !scoped;
  const showDisconnects = canReadState && canReadEvents;
  const showDashboards = canReadDashboards && dashboards.current !== null;
  const refreshRegistry = devices.refetch;
  const refreshDashboards = dashboards.refetch;
  const refreshDemoResources = useCallback(() => {
    refreshRegistry();
    refreshDashboards();
  }, [refreshRegistry, refreshDashboards]);
  const demo = canRunDemo && claims && (
    <Suspense fallback={null}>
      <DemoPanel key={claims.tenant} tenant={claims.tenant} inline={showSetup} onResourcesChanged={refreshDemoResources} />
    </Suspense>
  );

  return (
    <PageShell
      title={user ? t('common:homeWelcome', { name: user.displayName }) : t('common:homeWelcomeAnon')}
      description={t(showSetup ? 'setupIntro' : 'overviewIntro')}
      banner="dashboard"
      bodyClassName={homeBody}
    >
      {checkingRegistry ? <LoadingState description={t('checkingFleet')} className="h-24" /> : (
        <>
          {(showSetup || firstDevice && (canManageDevices || canManageDashboards)) && (
            <GettingStarted
              device={firstDevice}
              canManageDevices={canManageDevices}
              canReadEvents={canReadEvents}
              canReadDashboards={canReadDashboards}
              canManageDashboards={canManageDashboards}
              dashboards={dashboards}
            >
              {showSetup && demo}
            </GettingStarted>
          )}
          {!showSetup && (
            <>
              {demo}
              {devices.error && <PanelNote>{t('fleetUnknown')}</PanelNote>}
              <Totals canReadDevices={checkRegistry} canReadState={canReadState && !scoped} canReadAlarms={canReadAlarms} />
              <div className={attentionGrid}>
                {canReadAlarms && <AlarmsPanel canReadDevices={canReadDevices} />}
                {(showDisconnects || showDashboards) && (
                  <div className="grid min-w-0 gap-4">
                    {showDisconnects && <DisconnectsPanel canReadDevices={canReadDevices} />}
                    {showDashboards && <DashboardsPanel query={dashboards} />}
                  </div>
                )}
              </div>
              <div className={workGrid}>
                {showBulk && <BulkChangesPanel />}
                {updates.canRead && !scoped && <RolloutsPanel />}
                {username && showAlarmApprovals && <ApprovalsPanel area={alarmProposalArea} username={username} />}
                {username && showCommandApprovals && <ApprovalsPanel area={COMMAND_PROPOSAL_AREA} username={username} />}
              </div>
            </>
          )}
        </>
      )}
    </PageShell>
  );
}
