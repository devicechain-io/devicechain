// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The console layout gate's page: one dashboard-editor surface, drawn by the console's own
// components at whatever viewport the browser has, in light or dark, in any shipped locale.
//
//   layout.html?surface=versions           the dashboard Version history drawer, with a
//                                          history in which every row but the live one
//                                          offers both Make live and Roll back
//   layout.html?surface=canvas&selected=ID the editor canvas with widget ID selected, so its
//                                          toolbar (Grid, Relative, Duplicate, ...) is shown
//   layout.html?surface=settings           the widget settings panel for an alarm table whose pinned
//                                          device-type list holds a type the catalogue lacks
//   layout.html?surface=decoder            the device-profile Decoder tab, over a decoder with a field row,
//                                          a JSON-less raw row and a map row, a vector and a draft that
//                                          differs from the active version
//   layout.html?surface=header             a standard page header whose action slot holds four filters
//                                          (one with no width of its own) and a button, beside a 16rem
//                                          sidebar, as the Alarms page lays it out
//   layout.html?surface=chrome             narrow chrome: every sidebar section open, the language picker at
//                                          the user menu's width, and a form row whose first field holds a
//                                          value longer than the field
//   layout.html?surface=alarm-tabs         an alarm table grouped by device type, with 24 long type names
//   layout.html?surface=fleet-name         a 500 px fleet table whose first device has no name and a long ID
//   &menu=1                                (canvas) the page's Add widget button above the canvas
//   &labels=none                           (versions) a history in which no version has a label
//   &lang=es                               the locale (default en)
//   &theme=light                           light; anything else is dark, the console default
//
// DATA. The drawer reads its history over GraphQL; this page answers those requests itself
// (a fetch stub keyed by operation name), so it needs no backend and the rows are the same on
// every run. The history is written to be WIDE: a long label, a long unbroken publisher
// address, the live badge — the shapes that push the action buttons toward the drawer's edge.
//
// The page reports through attributes on <html>, never text: data-gate="ready", or
// data-gate="error" with data-gate-error.

import '@/i18n/config';
import '@fontsource-variable/inter';
import '@/index.css';

import {
  parseDashboardDefinition, SyntheticDataSource,
  type AlarmStreamSink, type AlarmSubscription, type DatasourceSelector, type MemberSink,
} from '@devicechain/dashboards';
import BroadcastPlayer from '@devicechain/host-widgets/broadcast';
import '@devicechain/host-widgets/broadcast.css';
import { createBuiltinWidgetRegistry, DashboardRenderer } from '@devicechain/widgets';
import i18n from 'i18next';
import { useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';

import { AuthProvider } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { Input } from '@/components/ui/input';
import { PageShell } from '@/components/ui/page-shell';
import { Sidebar, SidebarContent, SidebarGroup, SidebarMenu, SidebarProvider } from '@/components/ui/sidebar';
import { LocaleSwitcher } from '@/components/LocaleSwitcher';
import { ToastProvider } from '@/components/ui/toast';
import { isLeaf, NAV, NavSectionView } from '@/routes/AppSidebar';
import { AddWidgetMenu } from '@/routes/dashboards/editor/AddWidgetMenu';
import { WidgetConfigPanel } from '@/routes/dashboards/editor/WidgetConfigPanel';
import { DashboardCanvas } from '@/routes/dashboards/editor/DashboardCanvas';
import { VersionHistorySheet } from '@/routes/dashboards/editor/VersionHistorySheet';
import { DecoderPanelView } from '@/routes/device-profiles/decoder/DecoderPanel';
import { blankField, buildDocument, emptyState, newId } from '@/routes/device-profiles/decoder/model';
import '@/i18n/lazy/deviceProfiles';

const LIVE_VERSION = 3;

// &labels=none drops every label: the first column then holds only a number and, on the live
// row, the badge, so it is the column a table short of room squeezes hardest. That is the
// history in which the badge once broke inside its word.
const UNLABELLED = new URLSearchParams(window.location.search).get('labels') === 'none';

const VERSIONS = [
  { version: 4, label: 'Night shift tuning', publishedBy: 'operations.engineering.lead@plant-north.example.com' },
  { version: 3, label: 'Quarterly review layout', publishedBy: 'operations.engineering.lead@plant-north.example.com' },
  { version: 2, label: null, publishedBy: 'a@example.com' },
  { version: 1, label: 'Initial', publishedBy: null },
].map((v) => ({ ...v, label: UNLABELLED ? null : v.label, description: null, publishedAt: '2026-12-28T22:58:58Z' }));

// The Decoder tab's decoder: a table row, a raw row and a map row, with a vector, so every row
// kind and the vectors list are on screen. The active version holds an older one, so the badge
// shows the draft differing.
function decoderDocument(older: boolean): string {
  const st = emptyState();
  st.sections[0].fPort = '2';
  st.sections[0].rows = [
    { id: newId(), kind: 'field', field: { ...blankField(), key: 'temperature', type: 'i16', offset: '1', div: '10', add: '-40' } },
    { id: newId(), kind: 'cel', key: 'battery', expr: 'double(u8(frame, 5)) / 2.0', when: 'size(frame) > 5' },
    { id: newId(), kind: 'map', map: 'lpp.decode(slice(frame, 6, size(frame) - 6))', prefix: 'lpp.', maxKeys: '16', when: '' },
  ];
  st.vectors = [
    { id: newId(), name: 'room sensor', kind: 'frameHex', text: '0100D7000A', fPort: '2', fCnt: '', inputExtra: {}, expect: [{ id: newId(), key: 'temperature', value: '-18.5' }] },
  ];
  if (older) st.sections[0].name = 'uplink';
  return buildDocument(st).text as string;
}
const storedDecoder = (document: string) => ({ kind: 'CEL', envVersion: 1, input: 'FRAME', document, maxReadings: 18, estimatedCost: 140 });

// The canned answers, by GraphQL operation name. An operation not listed is an error, so a new
// request the drawer starts making shows up here rather than rendering as an empty state.
const ANSWERS: Record<string, unknown> = {
  DashboardVersions: { dashboardVersions: VERSIONS },
  DashboardPublishedVersion: { dashboard: { publishedVersion: LIVE_VERSION } },
  // The device-type catalogue the settings panel's pickers read: one type, so the other pinned
  // row's token is "unknown", and long enough to need more than a phone row's width.
  ProfileDecoder: {
    deviceProfilesByToken: [
      {
        token: 'thermostat',
        decoder: storedDecoder(decoderDocument(false)),
        activeProfileVersion: { version: 3, decoder: storedDecoder(decoderDocument(true)) },
      },
    ],
  },
  MetricDefinitions: {
    metricDefinitions: {
      results: [
        { token: 'temperature', metricKey: 'temperature', dataType: 'DOUBLE', calculated: false },
        { token: 'battery', metricKey: 'battery', dataType: 'DOUBLE', calculated: false },
      ],
      pagination: { pageStart: 0, pageEnd: 0, totalRecords: 2 },
    },
  },
  PayloadDecoderFunctions: {
    payloadDecoderFunctions: [
      { name: 'i16be', signature: 'i16be(b bytes, off int) int', description: 'Signed 16-bit big endian integer at a byte offset.' },
      { name: 'lpp.decode', signature: 'lpp.decode(b bytes) map(string, double)', description: 'Cayenne LPP: channel-suffixed keys such as temperature_1.' },
    ],
  },
  TestPayloadDecoder: {
    testPayloadDecoder: {
      ok: true, ignored: false, section: 'telemetry', readings: [{ key: 'temperature', value: '-18.5' }], skipped: [], error: null, cost: 21,
      vectors: [{ name: 'room sensor', ok: true, error: null, cost: 21 }], uplinks: 0,
    },
  },
  PayloadDecoderHealth: { payloadDecoderHealth: { decoded: 1284503, ignored: 1204, failed: 37, suppressed: 112 } },
  PayloadDecoderSamples: {
    payloadDecoderSamples: [
      { id: '41', profileVersion: 3, createdAt: '2026-12-28T22:58:58Z', deviceToken: 'room-sensor-with-a-long-device-token-0042', reason: 'missing_input', error: 'decode_failed: missing_input: sections[0].outputs[1].expr: frame is 3 bytes, expression reads byte 4' },
      { id: '40', profileVersion: 3, createdAt: '2026-12-28T22:50:01Z', deviceToken: 'room-sensor-7', reason: 'invalid_output', error: 'decode_failed: invalid_output: temperature' },
    ],
  },
  Integrations: { integrations: { results: [{ token: 'ttn', name: 'The Things Network', type: 'TTS_V3' }], pagination: { totalRecords: 1 } } },
  DeviceTypes: {
    deviceTypes: { results: [{ token: 'thermostat', name: 'Thermostat' }], pagination: { totalRecords: 1 } },
  },
};

const realFetch = window.fetch.bind(window);
window.fetch = async (input, init) => {
  const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
  if (!url.includes('/graphql')) return realFetch(input, init);
  const body = JSON.parse(String(init?.body ?? '{}')) as { query?: string };
  const op = /(?:query|mutation)\s+(\w+)/.exec(body.query ?? '')?.[1] ?? '?';
  const data = ANSWERS[op];
  const payload = data === undefined ? { errors: [{ message: `layout gate: no answer for ${op}` }] } : { data };
  return new Response(JSON.stringify(payload), { status: 200, headers: { 'Content-Type': 'application/json' } });
};

const gauge = (id: string, title: string, col: number, row: number, cols: number, rows: number) => ({
  id,
  type: 'gauge',
  layout: { base: { mode: 'grid' as const, col, row, cols, rows } },
  options: { title, min: 0, max: 100 },
});

// A board with widgets at the top edge (row 0, where nothing sits above them), beside each
// other, and below another, each with a title long enough to reach under a toolbar.
const BOARD = parseDashboardDefinition({
  title: 'Layout gate',
  widgets: [
    gauge('top-left', 'Boiler outlet temperature', 0, 0, 3, 3),
    gauge('top-right', 'Condenser return pressure', 9, 0, 3, 3),
    gauge('below', 'Feedwater pump discharge flow', 0, 3, 4, 3),
    gauge('narrow', 'Stack oxygen', 4, 3, 2, 2),
  ],
});

const LABEL_BOARD = parseDashboardDefinition({
  title: 'Plant annotations',
  widgets: [
    {
      id: 'shift-label', type: 'label',
      layout: { base: { mode: 'grid', col: 0, row: 1, cols: 5, rows: 1 } },
      options: { text: 'Night shift handover\nCheck the condenser\nConfirm the pump is ready', fontSize: 20 },
    },
    ...BOARD.widgets,
  ].filter((widget) => widget.id !== 'top-left'),
});

const WALL_BOARD = parseDashboardDefinition({
  title: 'North plant operations',
  widgets: [
    {
      id: 'heading', type: 'label',
      layout: { base: { mode: 'grid', col: 0, row: 0, cols: 12, rows: 1 } },
      options: { text: 'North plant · Shift overview', fontSize: 38 },
    },
    ...['Cooling loop', 'Condenser', 'Feedwater', 'Boiler outlet', 'Return flow', 'Stack oxygen'].map((title, index) => ({
      ...gauge(`wall-${index}`, title, index % 3 * 4, 1 + Math.floor(index / 3) * 3, 4, 3),
      datasource: { kind: 'device', deviceToken: `unit-${index}`, measurements: ['reading'] },
    })),
  ],
  broadcast: {
    site: 'North plant operations',
    scenes: [
      { title: 'Whole plant overview', caption: 'Cooling, feedwater and boiler readings', durationSeconds: 300, transition: 'push' },
      { title: 'Condenser', durationSeconds: 300, transition: 'pan', widgetIds: ['wall-1'] },
    ],
  },
});

function Wall({ longTitle }: { longTitle: boolean }) {
  const [hub] = useState(() => new SyntheticDataSource({ generator: 'sine', min: 38, max: 76 }));
  const show = WALL_BOARD.broadcast!;
  return (
    <div className="fixed inset-0">
      <BroadcastPlayer
        renderer={{ definition: WALL_BOARD, hub }}
        show={longTitle ? {
          ...show,
          scenes: [{ ...show.scenes[0], title: 'NorthPlantOperations'.repeat(10) }, show.scenes[1]],
        } : show}
        demo
        locale={i18n.language}
        label={(key, values) => i18n.t(`broadcast_${key}`, { ns: 'dashboards', count: values?.count ?? 0 })}
      />
    </div>
  );
}

// Data past what a board's own shape allows for: many device types, and one very long device ID.
class LongDataSource extends SyntheticDataSource {
  override subscribeAlarms(subscription: AlarmSubscription, sink: AlarmStreamSink) {
    if (!subscription.countByDeviceType) return super.subscribeAlarms(subscription, sink);
    const typeCounts = Array.from({ length: 24 }, (_, i) => ({
      deviceType: { token: `type-${i}`, name: `Refrigerated container monitoring unit model ${i + 1}` },
      severity: 'CRITICAL', count: 1,
    }));
    sink.next({ alarms: [], total: typeCounts.length, typeCounts });
    return () => {};
  }

  override subscribeMembers(_datasource: DatasourceSelector, sink: MemberSink) {
    const token = 'IMPORTEDCOLDSTORAGEUNIT'.repeat(4);
    sink.roster({ members: [{ token, name: null }], total: 1, unbound: false });
    sink.next({ id: token, deviceToken: token, eventType: 0, occurredTime: new Date().toISOString(), name: 'temperature', value: 4, classifier: null });
    return () => {};
  }
}

function OneWidget({ widget, width }: { widget: Record<string, unknown>; width?: number }) {
  const [hub] = useState(() => new LongDataSource());
  return (
    <div style={{ width }}>
      <DashboardRenderer definition={parseDashboardDefinition({ title: 'x', widgets: [widget] })} hub={hub} seedHistory={false} />
    </div>
  );
}

function Ready({ children }: { children: React.ReactNode }) {
  useEffect(() => {
    document.documentElement.dataset.gate = 'ready';
  }, []);
  return <>{children}</>;
}

function Canvas({ initial, board = BOARD, top = 0 }: { initial: string | null; board?: typeof BOARD; top?: number }) {
  const [definition, setDefinition] = useState(board);
  const [selected, setSelected] = useState<string | null>(initial);
  const [hub] = useState(() => new SyntheticDataSource({ generator: 'sine', min: 42, max: 42 }));
  return (
    // Below the page's own bar it is in the flow of the page, as in the editor: a fixed box would stack by itself.
    <div style={top ? { position: 'relative', top, height: `calc(100vh - ${top}px)` } : { position: 'fixed', inset: 0 }} data-testid="canvas-host">
      <DashboardCanvas
        definition={definition}
        onChange={(next) => setDefinition(next)}
        onDuplicate={() => {}}
        onCopy={() => {}}
        hub={hub}
        bindings={{}}
        selectedId={selected}
        onSelect={setSelected}
      />
    </div>
  );
}

const EVERYTHING_OPEN = new Proxy({}, { get: () => true });

function Chrome() {
  return (
    <SidebarProvider>
      <Sidebar>
        <SidebarContent className="overflow-x-hidden" data-testid="nav">
          <SidebarGroup>
            <SidebarMenu>
              {NAV.map((node) => !isLeaf(node) && (
                <NavSectionView key={node.id} section={node} pathname="/none" stored={EVERYTHING_OPEN} onToggle={() => {}} />
              ))}
            </SidebarMenu>
          </SidebarGroup>
        </SidebarContent>
      </Sidebar>
      <div className="space-y-6 p-4">
        <div className="w-72 overflow-hidden px-3 py-2" data-testid="languages">
          <LocaleSwitcher className="w-full" twoColumns />
        </div>
        <div style={{ width: 420 }} data-testid="row">
          <FormRow>
            <FormField label="Type" htmlFor="row-type">
              <Combobox id="row-type" value="" onChange={() => {}} options={[]} placeholder="Selecciona un tipo de dispositivo para continuar" />
            </FormField>
            <FormField label="ID" htmlFor="row-id"><Input id="row-id" /></FormField>
          </FormRow>
        </div>
      </div>
    </SidebarProvider>
  );
}

function LabelViewer() {
  const [hub] = useState(() => new SyntheticDataSource({ generator: 'sine', min: 42, max: 42 }));
  return <DashboardRenderer definition={LABEL_BOARD} hub={hub} />;
}

async function main() {
  const params = new URLSearchParams(window.location.search);
  document.documentElement.classList.toggle('dark', params.get('theme') !== 'light');
  await i18n.changeLanguage(params.get('lang') ?? 'en');
  const surface = params.get('surface');
  let page: React.ReactNode;
  if (surface === 'versions') {
    page = (
      <VersionHistorySheet
        token="layout-gate"
        open
        onOpenChange={() => {}}
        saved={BOARD}
        dirty={false}
        saving={false}
        canWrite
        expectedUpdatedAt={null}
        onRolledBack={() => {}}
        onStripUnknownOptions={() => {}}
        onFitToLimits={() => {}}
      />
    );
  } else if (surface === 'canvas') {
    page = <Canvas initial={params.get('selected')} top={params.has('menu') ? 60 : 0} />;
    if (params.has('menu')) {
      page = (
        <>
          {page}
          <div style={{ position: 'fixed', top: 0, left: 0 }} data-testid="add-widget">
            <AuthProvider><AddWidgetMenu registry={createBuiltinWidgetRegistry()} onAdd={() => {}} /></AuthProvider>
          </div>
        </>
      );
    }
  } else if (surface === 'alarm-tabs') {
    page = <OneWidget widget={{
      id: 'alarms', type: 'alarm-table', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 6, rows: 4 } },
      options: { groupBy: 'deviceType' },
    }} />;
  } else if (surface === 'fleet-name') {
    page = <OneWidget width={500} widget={{
      id: 'fleet', type: 'fleet-table', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 12, rows: 6 } },
      datasource: { kind: 'anchor', anchor: { relationship: 'assigned-to', targetType: 'area', targetToken: 'plant' }, measurements: ['temperature'] },
      options: {},
    }} />;
  } else if (surface === 'chrome') {
    page = <Chrome />;
  } else if (surface === 'label') {
    page = <Canvas board={LABEL_BOARD} initial="shift-label" />;
  } else if (surface === 'label-viewer') {
    page = <LabelViewer />;
  } else if (surface === 'broadcast') {
    page = <Wall longTitle={params.has('longTitle')} />;
  } else if (surface === 'settings') {
    page = (
      <WidgetConfigPanel
        widget={{
          id: 'alarms',
          type: 'alarm-table',
          layout: { base: { mode: 'grid' as const, col: 0, row: 0, cols: 6, rows: 4 } },
          options: {
            groupBy: 'deviceType',
            deviceTypes: [{ token: 'thermostat' }, { token: 'retired-boiler-controller-v2-legacy' }],
          },
        }}
        datasource={undefined}
        slots={{}}
        onChange={() => {}}
        onDatasource={() => {}}
        onScope={() => {}}
        onClose={() => {}}
      />
    );
  } else if (surface === 'decoder') {
    page = (
      <div className="mx-auto max-w-6xl p-4" data-testid="decoder-host">
        <DecoderPanelView profileToken="thermostat" activeVersion={3} canWrite={params.get('readonly') !== '1'} />
      </div>
    );
  } else if (surface === 'header') {
    const options = [{ value: 'a', label: 'Option A' }, { value: 'b', label: 'Option B' }];
    page = (
      <div style={{ marginLeft: 256, height: '100vh' }}>
        <PageShell
          title="Alarms"
          description="Active and historical alarms across the tenant's devices"
          action={
            <div className="flex items-center gap-2">
              <Combobox className="h-9 w-36" placeholder="All states" value="" onChange={() => {}} options={options} />
              <Combobox className="h-9 w-40" placeholder="All severities" value="" onChange={() => {}} options={options} />
              <Combobox className="h-9 w-44" placeholder="Any acknowledgement" value="" onChange={() => {}} options={options} />
              <Combobox ariaLabel="History" placeholder="Any maintenance history" value="" onChange={() => {}} options={options} />
              <Button variant="outline" size="sm">Export</Button>
            </div>
          }
        >
          <p>Body</p>
        </PageShell>
      </div>
    );
  } else {
    throw new Error(`unknown layout surface '${surface}'`);
  }
  createRoot(document.getElementById('root')!).render(
    <ToastProvider>
      <ConfirmProvider>
        <MemoryRouter>
          <Ready>{page}</Ready>
        </MemoryRouter>
      </ConfirmProvider>
    </ToastProvider>,
  );
}

main().catch((err: unknown) => {
  const root = document.documentElement;
  root.dataset.gateError = err instanceof Error ? err.message : String(err);
  root.dataset.gate = 'error';
});
