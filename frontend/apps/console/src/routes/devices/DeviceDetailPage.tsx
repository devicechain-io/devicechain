// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/devices';
import { Suspense } from 'react';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/deviceEsim';
import { AlertTriangle, HelpCircle, Trash2, Wifi, WifiOff } from 'lucide-react';
import { StartMaintenanceAction, MaintenanceBanner } from '@/routes/alarm-maintenance/EntityMaintenance';
import { PageShell } from '@/components/ui/page-shell';
import { DeviceRejectedNotice } from './DeviceRejectedNotice';
import { SectionPanel } from '@/components/ui/section-panel';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { EmptyState } from '@/components/ui/empty-state';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
} from '@/components/ui/data-table';
import { useToast } from '@/components/ui/toast';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { useQuery } from '@/lib/hooks/use-query';
import { useAuth } from '@/auth/AuthProvider';
import { hasAuthority, isScoped } from '@devicechain/client';
import { getDevice, deleteDevice, getDeviceESIM } from '@/lib/api/device-management';
import { getDeviceState, getLatestMeasurements, getDroppedMeasurements } from '@/lib/api/device-state';
import { listPresenceTransitions } from '@/lib/api/event-management';
import { EventHistory } from '@/components/EventHistory';
import { formatTime } from '@/lib/utils';
import { presenceKind, presenceSourceLabelKey } from '@/lib/presence';
import { errMessage, useReload } from '@/routes/common';
import { DeviceForm } from '@/routes/devices/DeviceForm';
import { DeviceEnabledAction } from '@/routes/devices/DeviceEnabledAction';
import { DeviceGatewayPanel } from '@/routes/devices/DeviceGatewayPanel';
import { DeviceCommandsPanel, commandAnchor } from '@/routes/devices/DeviceCommandsPanel';
import { DeviceCredentialsPanel } from '@/routes/devices/DeviceCredentialsPanel';
import { DeviceConnectPanel } from '@/routes/devices/DeviceConnectPanel';
import { DeviceReplacementPanel } from '@/routes/devices/DeviceReplacementPanel';
import { DeviceAssignmentPanel } from '@/routes/devices/DeviceAssignmentPanel';
import { DeviceLocationPanel } from '@/routes/devices/DeviceLocationPanel';
import { DeviceConfigurationPanel } from '@/routes/devices/DeviceConfigurationPanel';
import { DeviceUpdatesPanel } from '@/routes/devices/DeviceUpdatesPanel';
import { DeviceProvisioningPanel } from '@/routes/devices/DeviceProvisioningPanel';
import { DeviceESIMPanel } from './DeviceESIMPanel';
import { DeviceAlarmsPanel } from '@/routes/devices/DeviceAlarmsPanel';
import { DroppedMeasurementsNotice, DroppedMeasurementsTable } from '@/routes/devices/DroppedMeasurements';
import { mayWrite } from '@/lib/scope';
import { useUpdateAccess } from '@/lib/updateAuthority';
import { EntityAttributesPanel } from '@/components/EntityAttributesPanel';
import { DeviceOverviewHeader, getOverviewAssignments } from './DeviceOverviewHeader';
import { OVERVIEW_REFRESH_MS, useOverviewQuery } from './device-overview-data';

const DeviceOverview = lazy(() => import('./DeviceOverview'));

// The tab that holds the device's live state, its latest readings and the discarded-keys table.
const CONNECTIVITY_TAB = 'connectivity';
const BODY_PADDING = 'p-4 sm:p-6';
const MANUAL_ACTIVATION = 'manual';

export default function DeviceDetailPage() {
  const { t } = useTranslation('devices');
  // The router hands the param over already decoded. Decoding it again turned a token
  // holding a '%' into a different token, or threw on one such as "a%zz".
  const token = useParams<{ token: string }>().token ?? '';
  const navigate = useNavigate();
  const { toast } = useToast();
  const confirm = useConfirm();
  const { claims } = useAuth();
  // Credentials are device:write, list included: for ACCESS_TOKEN the
  // readable credential id IS the bearer secret, so reading
  // one confers device impersonation. The panel only ever managed credentials and
  // its list content is privileged, so a caller without the authority gets no tab
  // at all rather than an empty one or a 403.
  const canWriteDevice = mayWrite(claims, 'device:write');
  const canManageCredentials = canWriteDevice;
  // A member limited to part of the tenant (a customer user) is served the device, its live
  // state, its events, its commands and its updates — not its assignment, its facet values
  // or its stored configuration, and no change to the device itself. Those tabs and actions
  // are left out for them rather than shown to fail.
  const scoped = isScoped(claims);
  // A customer user holding command:write may send to their devices but not cancel a command.
  const canSend = hasAuthority(claims, 'command:write');
  const canReadCommands = hasAuthority(claims, 'command:read');
  const canReadEvents = hasAuthority(claims, 'event:read');
  const canReadState = hasAuthority(claims, 'state:read');
  const canReadLocation = hasAuthority(claims, 'location:read');
  const canReadArea = hasAuthority(claims, 'area:read');
  const canReadCustomer = hasAuthority(claims, 'customer:read');
  // The Alarms tab lists what was raised on this device; alarm:read is what the list needs.
  const canReadAlarms = hasAuthority(claims, 'alarm:read');
  // The Updates tab belongs to an opt-in area: shown only once the area is KNOWN to be deployed
  // and the caller may read it (fail closed while discovery is pending), so it never appears
  // on an instance without update-management or 403s a caller without artifact:read.
  const updates = useUpdateAccess();

  const [version, reload] = useReload();
  const { data: device, loading, error } = useQuery(() => getDevice(token), [token, version], [token]);
  const canReadESIM = hasAuthority(claims, 'device:read');
  const canReadESIMIdentifiers = hasAuthority(claims, 'device:esim:identifiers:read');
  const esim = useQuery(
    () => canReadESIM ? getDeviceESIM(token) : Promise.resolve(null),
    [version], [token, canReadESIM, canReadESIMIdentifiers],
  );
  // The keys the platform discards from this device's messages. Read once, for the notice above
  // the tabs and the table on the Connectivity tab. A role without state:read, or any failure,
  // yields no notice (see DroppedMeasurementsNotice) rather than breaking the page.
  const { current: droppedResult } = useOverviewQuery(token, canReadState, () => getDroppedMeasurements(token), 0, version);
  const dropped = droppedResult?.value;
  const presence = useOverviewQuery(token, !!device && canReadState, () => getDeviceState(token), OVERVIEW_REFRESH_MS);
  const assignments = useOverviewQuery(token, !!device && !scoped && (canReadArea || canReadCustomer),
    () => getOverviewAssignments(token, canReadArea, canReadCustomer), 0, version);
  const [searchParams] = useSearchParams();
  const { hash, pathname } = useLocation();
  const canReadUpdates = updates.present && updates.canRead;
  const visibleTabs: Record<string, boolean> = {
    overview: true, basic: true, assignment: !scoped, gateway: !scoped, facets: !scoped,
    esim: canReadESIM && !!esim.data,
    connectivity: canReadState || canReadLocation || canReadEvents, events: canReadEvents,
    alarms: canReadAlarms, commands: canReadCommands || canSend, configuration: !scoped,
    updates: canReadUpdates, credentials: canManageCredentials, connect: canManageCredentials,
    replacement: canManageCredentials,
  };
  const requestedTab = searchParams.get('tab') ?? 'overview';
  const tab = visibleTabs[requestedTab] === true ? requestedTab : 'overview';
  const setTab = (value: string, nextHash = hash) => {
    const params = new URLSearchParams(searchParams);
    params.set('tab', value);
    navigate({ pathname, search: params.toString(), hash: nextHash }, { preventScrollReset: true });
  };
  const linkedCommandId = commandAnchor(hash, '#commandId-');
  const selectCommand = (commandToken: string) => setTab('commands', `#command-${encodeURIComponent(commandToken)}`);
  const openTab = (value: string, nextHash?: string) => {
    // Move focus before the overview link unmounts. Radix owns tab keyboard navigation.
    document.querySelector<HTMLButtonElement>(`[data-shot-tab="${value}"]`)?.focus();
    setTab(value, nextHash);
  };

  if (loading && !device) {
    return (
      <PageShell title={token} banner="devices">
        <LoadingState description={t('loadingDevice')} />
      </PageShell>
    );
  }
  if (error && !device) {
    return (
      <PageShell title={token} banner="devices">
        <ErrorState description={error} />
      </PageShell>
    );
  }
  if (!device) {
    return (
      <PageShell title={token} banner="devices">
        <ErrorState description={t('deviceNotFound', { token })} />
      </PageShell>
    );
  }

  const remove = async () => {
    if (
      !(await confirm({
        title: t('deleteDeviceTitle'),
        description: t('deleteDeviceConfirm', { token: device.token }),
        confirmLabel: t('delete'),
      }))
    )
      return;
    try {
      await deleteDevice(device.token);
      toast(t('deviceDeleted', { token: device.token }));
      navigate('/devices');
    } catch (err) {
      toast(errMessage(err), 'error');
    }
  };

  return (
    <PageShell
      banner="devices"
      bodyClassName={BODY_PADDING}
      header={<DeviceOverviewHeader
        device={device}
        state={presence.data?.value ?? null}
        stateKnown={presence.data !== null}
        stateUnavailable={presence.status === 'error'}
        areas={assignments.data?.value.areas ?? []}
        customers={assignments.data?.value.customers ?? []}
        actions={<>
          <StartMaintenanceAction target={{ type: 'DEVICE', token: device.token }} />
          {canWriteDevice && (
            <>
              <DeviceEnabledAction device={device} onChanged={reload} />
              <Button variant="destructive" size="sm" onClick={remove}>
                <Trash2 size={14} /> {t('delete')}
              </Button>
            </>
          )}
        </>}
      />}
    >
      <MaintenanceBanner target={{ type: 'DEVICE', token: device.token }} />
      <DroppedMeasurementsNotice rows={dropped} onShowDetails={() => setTab(CONNECTIVITY_TAB)} />
      {/* Connectivity + events sit in their own tabs, so they load only when
          opened and the page stays digestible. */}
      {canWriteDevice && <DeviceRejectedNotice deviceToken={device.token} />}
      <Tabs value={tab} onValueChange={setTab} activationMode={MANUAL_ACTIVATION}>
        <TabsList aria-label={t('overviewDeviceTabs')} className="overflow-x-auto whitespace-nowrap [&>button]:shrink-0">
          <TabsTrigger value="overview">{t('overviewTab')}</TabsTrigger>
          <TabsTrigger value="basic">{t('tabBasic')}</TabsTrigger>
          {visibleTabs.esim && <TabsTrigger value="esim">{t('deviceEsim:title')}</TabsTrigger>}
          {!scoped && <TabsTrigger value="assignment">{t('tabAssignment')}</TabsTrigger>}
          {!scoped && <TabsTrigger value="gateway">{t('tabGateway')}</TabsTrigger>}
          {/* The device's share of the facet-value authoring surface the other three
              member families get through the registry kit's detailTabs. */}
          {!scoped && <TabsTrigger value="facets">{t('facets:panelTab')}</TabsTrigger>}
          {visibleTabs.connectivity && <TabsTrigger value="connectivity">{t('tabConnectivity')}</TabsTrigger>}
          {visibleTabs.events && <TabsTrigger value="events">{t('tabEvents')}</TabsTrigger>}
          {canReadAlarms && <TabsTrigger value="alarms">{t('tabAlarms')}</TabsTrigger>}
          {visibleTabs.commands && <TabsTrigger value="commands">{t('tabCommands')}</TabsTrigger>}
          {!scoped && <TabsTrigger value="configuration">{t('tabConfiguration')}</TabsTrigger>}
          {updates.present && updates.canRead && (
            <TabsTrigger value="updates">{t('tabUpdates')}</TabsTrigger>
          )}
          {canManageCredentials && (
            <TabsTrigger value="credentials">{t('tabCredentials')}</TabsTrigger>
          )}
          {/* Send data writes the credential into its command, and for an ACCESS_TOKEN
              the credential id IS the bearer, so it rides the credentials gate. */}
          {canManageCredentials && (
            <TabsTrigger value="connect">{t('tabConnect')}</TabsTrigger>
          )}
          {/* Replacement rides the same gate as credentials, and for the same
              reason rather than by association: the mutation returns the credential
              minted for the incoming unit, whose id is the bearer for an
              ACCESS_TOKEN. Showing the tab to a viewer would present a form whose
              every submission 403s. */}
          {canManageCredentials && (
            <TabsTrigger value="replacement">{t('tabReplacement')}</TabsTrigger>
          )}
        </TabsList>
        <TabsContent value="overview">
          <Suspense fallback={<LoadingState description={t('overviewLoading')} />}>
            <DeviceOverview key={device.token} token={device.token} areas={assignments.data?.value.areas ?? []}
              canReadUpdates={canReadUpdates} openTab={openTab} />
          </Suspense>
        </TabsContent>
        <TabsContent value="basic">
          <SectionPanel>
            <DeviceForm
              // Re-seeded when the stored aliases change, so the form is measured against them.
              key={JSON.stringify(device.aliases ?? null)}
              device={device}
              offerAliases
              // Saves are refused for a member without device:write (and for any scoped
              // member), so the form is shown but not offered.
              readOnly={!canWriteDevice}
              onDone={(m) => {
                toast(m);
                reload();
              }}
            />
          </SectionPanel>
          {/* Provenance rides the credentials gate: the credential list it reads is device:write,
              and the profile fields are refused to a scoped member. */}
          {canManageCredentials && (
            <div className="mt-4">
              <DeviceProvisioningPanel key={device.token} deviceToken={device.token} canWrite={canManageCredentials} />
            </div>
          )}
        </TabsContent>
        {visibleTabs.esim && esim.data && (
          <TabsContent value="esim">
            <DeviceESIMPanel key={device.token} token={device.token} inventory={esim.data.inventory}
              canReadIdentifiers={canReadESIMIdentifiers} canRecord={canWriteDevice && canReadESIMIdentifiers}
              onRefresh={esim.refetch} />
          </TabsContent>
        )}
        <TabsContent value="assignment">
          <SectionPanel>
            <DeviceAssignmentPanel deviceToken={device.token} onChanged={assignments.refetch} />
          </SectionPanel>
        </TabsContent>
        <TabsContent value="gateway">
          <SectionPanel>
            <DeviceGatewayPanel key={device.token} deviceToken={device.token} canWrite={canManageCredentials} />
          </SectionPanel>
        </TabsContent>
        <TabsContent value="facets">
          <SectionPanel>
            <EntityAttributesPanel entityType="device" entityToken={device.token} />
          </SectionPanel>
        </TabsContent>
        <TabsContent value="connectivity">
          <div className="space-y-4">
            {canReadState && <SectionPanel title={t('tabConnectivity')}>
              <DeviceStatePanel presence={presence} />
            </SectionPanel>}
            {canReadEvents && <SectionPanel title={t('presenceTimelineTitle')}>
              <PresenceTimelinePanel deviceToken={device.token} />
            </SectionPanel>}
            {canReadState && <SectionPanel title={t('latestReadingsTitle')}>
              <DeviceReadingsPanel deviceToken={device.token} />
            </SectionPanel>}
            {Array.isArray(dropped) && dropped.length > 0 && (
              <SectionPanel>
                <DroppedMeasurementsTable rows={dropped} />
              </SectionPanel>
            )}
            {/* No SectionPanel wrapper here, deliberately: the position panel owns
                its own card because it can decide to render NOTHING. A device whose
                profile declares no position — and which has no stored position —
                gets no panel at all, and a wrapper here would leave its heading
                stranded above an empty box. */}
            {canReadLocation && <DeviceLocationPanel deviceToken={device.token} />}
          </div>
        </TabsContent>
        <TabsContent value="events">
          <SectionPanel>
            {/* Keyed by device so no filter or page of one device's history survives a move to another. */}
            <EventHistory key={device.token} deviceToken={device.token} />
          </SectionPanel>
        </TabsContent>
        {canReadAlarms && (
          <TabsContent value="alarms">
            <SectionPanel>
              <DeviceAlarmsPanel key={device.token} deviceToken={device.token} />
            </SectionPanel>
          </TabsContent>
        )}
        <TabsContent value="commands">
          <SectionPanel>
            <DeviceCommandsPanel
              deviceToken={device.token}
              deviceName={device.name || device.token}
              canRead={canReadCommands}
              canIssue={canSend}
              canCancel={canSend && !scoped}
              anchorToken={commandAnchor(hash)}
              anchorId={linkedCommandId}
              onSelectCommand={selectCommand}
            />
          </SectionPanel>
        </TabsContent>
        <TabsContent value="configuration">
          <SectionPanel>
            {/* Keyed by device so no state survives a move to another device. */}
            <DeviceConfigurationPanel
              key={device.token}
              deviceToken={device.token}
              canWrite={canManageCredentials}
            />
          </SectionPanel>
        </TabsContent>
        {updates.present && updates.canRead && (
          <TabsContent value="updates">
            <SectionPanel>
              <DeviceUpdatesPanel
                key={device.token}
                deviceToken={device.token}
                deviceEnabled={device.enabled}
                canWrite={updates.canWrite && !scoped}
              />
            </SectionPanel>
          </TabsContent>
        )}
        {canManageCredentials && (
          <TabsContent value="credentials">
            <SectionPanel>
              <DeviceCredentialsPanel deviceToken={device.token} />
            </SectionPanel>
          </TabsContent>
        )}
        {canManageCredentials && (
          <TabsContent value="connect">
            <SectionPanel title={t('tabConnect')}>
              <DeviceConnectPanel key={device.token} deviceToken={device.token} deviceEnabled={device.enabled} />
            </SectionPanel>
          </TabsContent>
        )}
        {canManageCredentials && (
          <TabsContent value="replacement">
            <SectionPanel>
              <DeviceReplacementPanel deviceToken={device.token} />
            </SectionPanel>
          </TabsContent>
        )}
      </Tabs>
    </PageShell>
  );
}

// Share the live state read with the header so both display the same projection.
function DeviceStatePanel({ presence }: {
  presence: ReturnType<typeof useOverviewQuery<Awaited<ReturnType<typeof getDeviceState>>>>;
}) {
  const { t } = useTranslation('devices');
  const { data, loading, error } = presence;
  const state = data?.value;

  if (!data && loading) return <LoadingState description={t('loadingState')} />;
  if (!data && error) return <ErrorState description={error} />;
  if (!data) return null;
  if (!state) return <EmptyState description={t('noStateRecorded')} />;

  const kind = presenceKind(state);
  const sourceKey = presenceSourceLabelKey(state.presenceSource);

  return (
    <div className="space-y-4">
      <div>
        {kind === 'online' ? (
          <Badge variant="success" className="gap-1">
            <Wifi size={12} /> {t('online')}
          </Badge>
        ) : kind === 'disconnected' ? (
          // A transport reported this device gone, so the confident word is earned.
          <Badge variant="outline" className="gap-1 text-muted-foreground">
            <WifiOff size={12} /> {t('disconnected')}
          </Badge>
        ) : (
          // Silence, not a reported death. Amber rather than muted because this is
          // unresolved, not settled — and it keeps the shipped "Offline" wording.
          <Badge variant="warning" className="gap-1">
            <HelpCircle size={12} /> {t('offline')}
          </Badge>
        )}
      </div>
      {/*
        The quiet case, and no other. An operator who reads "Offline" is owed the one
        sentence that says what the platform actually observed, because on an inferred
        row it observed nothing at all.

        🔴 It states the PRESENCE fact and points at the Commands tab rather than
        predicting what will happen to a command. Whether a command is held, parked or
        refused outright depends on the device's TRANSPORT, which this screen has no
        vocabulary for — command-delivery decides that, and re-deriving its verdict
        here is how the two come to disagree.

        🔴 It also does not name a timeout. The inferred window is a platform-wide ten
        minutes and is documented as not adjustable; naming one here would imply a
        per-device override the product does not offer.
      */}
      {kind === 'quiet' && (
        <div className="space-y-1 rounded-md border border-warning/40 bg-warning/5 p-3">
          <p className="flex items-center gap-2 text-sm font-medium text-warning">
            <AlertTriangle size={16} /> {t('quietPresenceTitle')}
          </p>
          <p className="text-sm text-muted-foreground">{t('quietPresenceBody')}</p>
        </div>
      )}
      <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm">
        <dt className="text-muted-foreground">{t('presenceSourceLabel')}</dt>
        {/*
          An unrecognised source is shown verbatim rather than worded as one of the
          two we know. presenceKind has already treated it conservatively; dressing it
          up as "Inferred" would hide the disagreement worth seeing.
        */}
        <dd className="text-foreground">{sourceKey ? t(sourceKey) : state.presenceSource}</dd>
        {/*
          The last-applied presence transition's stamp. Null until any source has spoken
          for this device; a demoted (INFERRED) row still carries the stamp of the release.
          Session 0 means the transport reported none, which is not worth a row.
        */}
        <dt className="text-muted-foreground">{t('presenceTimeLabel')}</dt>
        <dd className="text-foreground" data-shot-mask>{formatTime(state.presenceTime)}</dd>
        {state.sessionId !== '0' && (
          <>
            <dt className="text-muted-foreground">{t('presenceSessionLabel')}</dt>
            <dd className="text-foreground" data-shot-mask>{state.sessionId}</dd>
          </>
        )}
        <dt className="text-muted-foreground">{t('lastConnectLabel')}</dt>
        <dd className="text-foreground" data-shot-mask>{formatTime(state.lastConnectTime)}</dd>
        <dt className="text-muted-foreground">{t('lastActivityLabel')}</dt>
        <dd className="text-foreground" data-shot-mask>{formatTime(state.lastActivityTime)}</dd>
        <dt className="text-muted-foreground">{t('lastDisconnectLabel')}</dt>
        <dd className="text-foreground" data-shot-mask>{formatTime(state.lastDisconnectTime)}</dd>
      </dl>
    </div>
  );
}

// PresenceTimelinePanel lists the device's recent presence transitions, newest first: the
// history behind the live card above it. Loads independently: a role without event:read gets
// an ErrorState here rather than a broken page.
//
// 🔴 A transition is worded as the transport reported it. DEMOTED is not a connectivity edge
// (the device was released back to inferred presence), so it is never rendered as a
// disconnect, and an unrecognised state is shown verbatim rather than guessed at.
const PRESENCE_TRANSITION_KEYS: Record<string, string> = {
  CONNECTED: 'presenceTransition_CONNECTED',
  DISCONNECTED: 'presenceTransition_DISCONNECTED',
  DEMOTED: 'presenceTransition_DEMOTED',
};
const PRESENCE_TIMELINE_PAGE = 10;

function PresenceTimelinePanel({ deviceToken }: { deviceToken: string }) {
  const { t } = useTranslation('devices');
  const { data, loading, error } = useQuery(
    () => listPresenceTransitions({ deviceToken, pageNumber: 1, pageSize: PRESENCE_TIMELINE_PAGE }),
    [deviceToken],
  );

  if (loading) return <LoadingState description={t('loadingPresenceTimeline')} />;
  if (error) return <ErrorState description={error} />;

  const results = data?.results ?? [];
  if (results.length === 0) {
    return <EmptyState description={t('noPresenceTransitions')} />;
  }

  return (
    <div className="space-y-3" data-testid="presence-timeline">
      <DataTable>
        <DataTableHead>
          <DataTableHeaderCell>{t('occurredColumn')}</DataTableHeaderCell>
          <DataTableHeaderCell>{t('presenceTransitionColumn')}</DataTableHeaderCell>
          <DataTableHeaderCell>{t('presenceReasonColumn')}</DataTableHeaderCell>
          <DataTableHeaderCell>{t('presenceSessionColumn')}</DataTableHeaderCell>
        </DataTableHead>
        <DataTableBody>
          {results.map((row, i) => {
            const key = PRESENCE_TRANSITION_KEYS[row.state];
            return (
              <DataTableRow key={`${row.occurredTime}-${row.state}-${row.sessionId}-${i}`}>
                <DataTableCell className="text-muted-foreground" data-shot-mask>
                  {formatTime(row.occurredTime)}
                </DataTableCell>
                <DataTableCell className="text-foreground">{key ? t(key) : row.state}</DataTableCell>
                <DataTableCell className="text-muted-foreground">{row.reason ?? ''}</DataTableCell>
                <DataTableCell className="text-muted-foreground" data-shot-mask>
                  {row.sessionId === '0' ? '' : row.sessionId}
                </DataTableCell>
              </DataTableRow>
            );
          })}
        </DataTableBody>
      </DataTable>
      {data?.pagination.hasMore && (
        <p className="text-xs text-muted-foreground">{t('showingRecentTransitions')}</p>
      )}
    </div>
  );
}

// DeviceReadingsPanel shows the current value of each measurement the device has
// reported — the O(1) latest-value projection from device-state. Loads
// independently: if the role lacks state:read the query errors and this panel
// degrades to an ErrorState rather than breaking the page.
function DeviceReadingsPanel({ deviceToken }: { deviceToken: string }) {
  const { t } = useTranslation('devices');
  const { data, loading, error } = useQuery(
    () => getLatestMeasurements(deviceToken),
    [deviceToken],
  );

  if (loading) return <LoadingState description={t('loadingReadings')} />;
  if (error) return <ErrorState description={error} />;

  const readings = data?.readings ?? [];
  // An older device-state (mid-upgrade) cannot serve a text reading: say so in its cell rather
  // than show it as having no value.
  const textServed = data?.textServed ?? true;
  if (readings.length === 0) {
    return <EmptyState description={t('noMeasurements')} />;
  }

  return (
    <DataTable>
      <DataTableHead>
        <DataTableHeaderCell>{t('measurementColumn')}</DataTableHeaderCell>
        <DataTableHeaderCell>{t('common:colValue')}</DataTableHeaderCell>
        <DataTableHeaderCell>{t('common:colUpdated')}</DataTableHeaderCell>
      </DataTableHead>
      <DataTableBody>
        {readings.map((m) => (
          <DataTableRow key={m.id}>
            <DataTableCell className="font-medium text-foreground">{m.name}</DataTableCell>
            <DataTableCell className="max-w-[24rem] truncate font-mono text-foreground" data-shot-mask>
              {m.value == null && !textServed ? (
                <span className="font-sans text-muted-foreground">{t('readingTextAfterUpgrade')}</span>
              ) : (
                <span>{m.value ?? m.textValue ?? '—'}</span>
              )}
            </DataTableCell>
            <DataTableCell className="text-muted-foreground" data-shot-mask>{formatTime(m.occurredTime)}</DataTableCell>
          </DataTableRow>
        ))}
      </DataTableBody>
    </DataTable>
  );
}
