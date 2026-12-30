// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// SyntheticDataSource — an offline, client-side data source for the dashboard
// PREVIEW mode (ADR-039). It implements the same WidgetDataSource contract the live
// DashboardHub does, so the renderer and widgets consume it unchanged — but instead
// of subscribing to backend telemetry it generates values from a chosen waveform.
// This lets an author validate layout, scales, and thresholds before any device has
// reported (and it works for ANY selector, including a slot with no binding — which
// the live hub renders empty — because it only reads the datasource's measurement
// names, never resolves
// a device).

import { alarmOverlaps, commandInRange } from './event-window';
import type { HistoryWindow } from './history';
import type { MemberRef, MemberRoster, MemberSeed, MemberSeedPlan, MemberSink, PresenceSink } from './members';
import type { MeasurementBucket } from './queries';
import type {
  AlarmStreamSink,
  AlarmSubscription,
  CommandDispatch,
  CommandStreamSink,
  CommandSubscription,
  LocationStreamSink,
  LocationSubscription,
  WidgetActions,
  WidgetDataSource,
  WidgetStreamSink,
} from './hub';
import type {
  AlarmDeviceType,
  AlarmRow,
  AlarmTypeCount,
  CommandRow,
  DatasourceSelector,
  DevicePresence,
  LocationSample,
  MeasurementSample,
} from './types';

// The waveforms an author can preview with. Sine is the default (smooth, obviously
// synthetic); ramp is a sawtooth; random-walk drifts within range.
export type SyntheticGenerator = 'sine' | 'ramp' | 'random-walk';

// Every generator id, for a picker. Ids only: the display name is the host's to localize,
// and the id is what a definition stores, so it never changes with the language.
export const SYNTHETIC_GENERATORS: ReadonlyArray<SyntheticGenerator> = ['sine', 'ramp', 'random-walk'];

export interface SyntheticDataSourceConfig {
  generator?: SyntheticGenerator;
  // Emit cadence in ms (also the backfill spacing). Default 1s.
  intervalMs?: number;
  // How many past points to backfill on subscribe so a chart shows a full waveform
  // immediately instead of drawing in one tick at a time. Default 60.
  backfill?: number;
  // The value range the waveforms span. Default 0..100.
  min?: number;
  // Default 100.
  max?: number;
  // Period of one sine/ramp cycle in ms. Default 60s.
  periodMs?: number;
  // The measurements that are on/off readings: each reports 0 or 1, never a value in between.
  onOff?: readonly string[];
}

// A measurement name for a selector that lists none (empty = "all" on the live hub);
// gives cards/gauges/charts something to render in preview.
const DEFAULT_NAME = 'value';

// The most buckets one preview read returns per measurement (the store's own ceiling is far higher).
const MAX_PREVIEW_BUCKETS = 500;

// A canonical spread of synthetic alarms (one per severity, mixed state/ack) so an
// author previewing an alarm table/count sees populated, representative rows before any
// real alarm has raised. The filter on the subscription is applied so the preview
// reflects the widget's configured scope-of-interest.
// The device types of the originators above, for a table that groups by type. device-99 has none
// (unresolved), which is the row a grouping widget keeps under All only.
const SYNTHETIC_DEVICE_TYPES: Readonly<Record<string, AlarmDeviceType>> = {
  'thermostat-01': { token: 'thermostat', name: 'Thermostat' },
  'sensor-14': { token: 'sensor', name: 'Sensor' },
  'sensor-03': { token: 'sensor', name: 'Sensor' },
  'gateway-02': { token: 'gateway', name: 'Gateway' },
};

function withType(token: string | null): Pick<AlarmRow, 'deviceType'> {
  const deviceType = token ? SYNTHETIC_DEVICE_TYPES[token] : undefined;
  return deviceType ? { deviceType } : {};
}

const SYNTHETIC_ALARMS: ReadonlyArray<
  Pick<
    AlarmRow,
    'severity' | 'state' | 'acknowledged' | 'alarmKey' | 'metricKey' | 'lastValue' | 'originatorToken' | 'alarmName' | 'unit' | 'originatorName'
  >
> = [
  { severity: 'CRITICAL', state: 'ACTIVE', acknowledged: false, alarmKey: 'over-temperature', metricKey: 'temperature', lastValue: 87.4, originatorToken: 'thermostat-01', alarmName: 'Over temperature', unit: '°C', originatorName: 'Thermostat 01' },
  { severity: 'MAJOR', state: 'ACTIVE', acknowledged: true, alarmKey: 'low-battery', metricKey: 'battery', lastValue: 12, originatorToken: 'sensor-14', alarmName: 'Low battery', unit: '%', originatorName: 'Sensor 14' },
  { severity: 'MINOR', state: 'ACTIVE', acknowledged: false, alarmKey: 'humidity-high', metricKey: 'humidity', lastValue: 78, originatorToken: 'sensor-03', alarmName: 'High humidity', unit: '%', originatorName: 'Sensor 03' },
  { severity: 'WARNING', state: 'CLEARED', acknowledged: true, alarmKey: 'signal-weak', metricKey: 'rssi', lastValue: -89, originatorToken: 'gateway-02', alarmName: 'Weak signal', unit: 'dBm', originatorName: 'Gateway 02' },
  { severity: 'INDETERMINATE', state: 'ACTIVE', acknowledged: false, alarmKey: 'self-test', metricKey: 'status', lastValue: null, originatorToken: 'device-99', alarmName: 'Self test', unit: null, originatorName: 'Device 99' },
];

// A canonical spread of synthetic commands (one per lifecycle stage) so an author
// previewing a command-button sees a populated, representative history — an in-flight
// command, one withheld for an absent device, one parked after finding nobody home, a
// completed one, a failure, a cancellation — before any real command has been issued.
//
// `dispatched` says whether this command was ever actually put on the wire, which is
// what decides sentTime below. It is a per-fixture fact, not something derivable from
// the status: a CANCELLED command may have been called off while still held (never
// sent) or after dispatch, and the preview picks the former.
const SYNTHETIC_COMMANDS: ReadonlyArray<
  Pick<CommandRow, 'name' | 'status' | 'payload' | 'responsePayload' | 'error'> & { dispatched: boolean }
> = [
  { name: 'reboot', status: 'SENT', payload: '{"delaySeconds":5}', responsePayload: null, error: null, dispatched: true },
  // Early in the list on purpose: an author can cap the widget's row count, and a
  // withheld command is the state a preview most needs to show.
  { name: 'self-test', status: 'HELD', payload: null, responsePayload: null, error: null, dispatched: false },
  // The other way a command ends up waiting on an absent device: this one was published
  // and found nobody there, so it is parked until the device wakes. Included next to HELD
  // because the two look alike in a list and an author laying out a command-button needs
  // to see that they are distinguishable. `dispatched` is false, matching the service: it
  // CLEARS sent_time when it parks a command, because a dispatch that reached nobody sent
  // nothing. That is also why a parked command is still cancellable — nothing has taken
  // delivery of it.
  { name: 'sync-clock', status: 'PARKED', payload: null, responsePayload: null, error: null, dispatched: false },
  { name: 'set-interval', status: 'SUCCESSFUL', payload: '{"seconds":30}', responsePayload: '{"ok":true}', error: null, dispatched: true },
  { name: 'calibrate', status: 'QUEUED', payload: null, responsePayload: null, error: null, dispatched: false },
  { name: 'firmware-update', status: 'FAILED', payload: '{"version":"2.1.0"}', responsePayload: null, error: 'device offline', dispatched: true },
  { name: 'open-valve', status: 'CANCELLED', payload: '{"percent":100}', responsePayload: null, error: null, dispatched: false },
];

// The device a synthetic command-button reports as its target, so the Send control
// renders (a real widget needs a bound device to issue against).
const SYNTHETIC_COMMAND_DEVICE = 'synthetic-device';

// A canonical spread of synthetic positions so an author previewing a map sees markers
// laid out the way a real fleet would be — several devices a short distance apart, at a
// zoom a map actually renders at, rather than one dot in the middle.
//
// 🔴 THE OPTIONALS ARE DELIBERATELY MIXED, INCLUDING NULLS AND A GENUINE ZERO. Preview
// is where an author decides what a marker looks like, so it must show the real range:
// `sp-loader-03` reports no heading and no speed at all (a receiver that does not supply
// them), while `sp-dozer-01` reports speed 0 — parked, which is a reading, not an
// absence. A preview that filled every optional in would teach an author that a marker
// always has a heading, and the first real fleet would prove otherwise.
const SYNTHETIC_LOCATIONS: ReadonlyArray<
  Pick<LocationSample, 'deviceToken' | 'latitude' | 'longitude' | 'elevation' | 'accuracy' | 'speed' | 'heading'>
> = [
  { deviceToken: 'sp-dozer-01', latitude: 33.749, longitude: -84.388, elevation: 320.5, accuracy: 4.2, speed: 0, heading: 271.5 },
  { deviceToken: 'sp-excavator-02', latitude: 33.7512, longitude: -84.3858, elevation: 318.1, accuracy: 3.1, speed: 1.4, heading: 88 },
  { deviceToken: 'sp-loader-03', latitude: 33.7468, longitude: -84.3903, elevation: null, accuracy: 9.8, speed: null, heading: null },
  { deviceToken: 'sp-truck-04', latitude: 33.7481, longitude: -84.3841, elevation: 315.9, accuracy: 2.5, speed: 8.3, heading: 12.25 },
];

const previewHome = (deviceToken: string) =>
  SYNTHETIC_LOCATIONS.find((l) => l.deviceToken === deviceToken) ?? SYNTHETIC_LOCATIONS[0]!;

// Deterministic small hash of a name → a stable phase offset, so multiple series on
// one dashboard are visibly out of phase rather than overlapping identically.
function hashName(name: string): number {
  let h = 0;
  for (let i = 0; i < name.length; i++) h = (Math.imul(h, 31) + name.charCodeAt(i)) | 0;
  return h >>> 0;
}

function clamp(v: number, min: number, max: number): number {
  return v < min ? min : v > max ? max : v;
}

export class SyntheticDataSource implements WidgetDataSource, WidgetActions {
  private readonly generator: SyntheticGenerator;
  private readonly intervalMs: number;
  private readonly backfill: number;
  private readonly min: number;
  private readonly max: number;
  private readonly periodMs: number;
  private readonly onOff: readonly string[];
  // Live timers, tracked so disposeAll() can stop every widget's stream at once.
  private readonly timers = new Set<ReturnType<typeof setInterval>>();

  constructor(config: SyntheticDataSourceConfig = {}) {
    this.generator = config.generator ?? 'sine';
    // Guard the divisors/counts so a misconfigured host can't produce NaN values
    // (periodMs:0 → tMs/0) or a zero-delay flood: intervalMs/periodMs floor at 1ms,
    // backfill can't go negative.
    this.intervalMs = Math.max(1, config.intervalMs ?? 1000);
    this.backfill = Math.max(0, config.backfill ?? 60);
    this.min = config.min ?? 0;
    this.max = config.max ?? 100;
    this.periodMs = Math.max(1, config.periodMs ?? 60_000);
    this.onOff = config.onOff ?? [];
  }

  subscribeWidget(datasource: DatasourceSelector, sink: WidgetStreamSink): () => void {
    const names = datasource.measurements.length > 0 ? datasource.measurements : [DEFAULT_NAME];
    // Per-name random-walk state, private to this subscription so two widgets don't
    // share (and corrupt) each other's walk.
    const walk = new Map<string, number>();
    let seq = 0;

    const emit = (name: string, tMs: number): void => {
      const value = this.valueFor(name, tMs, walk);
      const s: MeasurementSample = {
        id: `syn-${seq++}`,
        deviceToken: 'synthetic',
        eventType: 0,
        occurredTime: new Date(tMs).toISOString(),
        name,
        value,
        classifier: null,
      };
      sink.next(s);
    };

    // Backfill oldest → newest so the widget window is chronological (and the
    // random-walk advances forward through the backfilled points).
    const now = Date.now();
    for (let i = this.backfill - 1; i >= 0; i--) {
      const tMs = now - i * this.intervalMs;
      for (const name of names) emit(name, tMs);
    }

    const timer = setInterval(() => {
      const tMs = Date.now();
      for (const name of names) emit(name, tMs);
    }, this.intervalMs);
    this.timers.add(timer);

    return () => {
      if (this.timers.delete(timer)) clearInterval(timer);
    };
  }

  // subscribeAlarms emits a synthetic alarm snapshot for preview. The canonical set is
  // filtered by the subscription (state/severity/ack) so the preview reflects what the
  // widget is configured to show; scope (datasource) is ignored — preview never resolves
  // a device. Re-emits on the same cadence with advancing raised times so the table
  // looks live. Returns whole snapshots, matching the live hub's contract.
  subscribeAlarms(subscription: AlarmSubscription, sink: AlarmStreamSink): () => void {
    const typed = subscription.enrichDeviceType === true;
    const matches = SYNTHETIC_ALARMS.filter(
      (a) =>
        (subscription.deviceType === undefined ||
          SYNTHETIC_DEVICE_TYPES[a.originatorToken ?? '']?.token === subscription.deviceType) &&
        (!subscription.state || a.state === subscription.state) &&
        (!subscription.severity || a.severity === subscription.severity) &&
        (subscription.acknowledged == null || a.acknowledged === subscription.acknowledged),
    );

    const emit = (): void => {
      const now = Date.now();
      const rows: AlarmRow[] = matches.map((a, i) => {
        const raised = new Date(now - i * 45_000).toISOString();
        return {
          token: `syn-alarm-${i}`,
          originatorType: 'device',
          alarmKey: a.alarmKey,
          metricKey: a.metricKey,
          state: a.state,
          acknowledged: a.acknowledged,
          severity: a.severity,
          originatorToken: a.originatorToken,
          lastValue: a.lastValue,
          lastValueMetricKey: a.lastValue === null ? null : a.metricKey,
          alarmName: a.alarmName,
          unit: a.unit,
          originatorName: a.originatorName,
          raisedTime: raised,
          clearedTime: a.state === 'CLEARED' ? raised : null,
          acknowledgedTime: a.acknowledged ? raised : null,
          acknowledgedBy: a.acknowledged ? 'preview@devicechain' : null,
          ...(typed ? withType(a.originatorToken) : {}),
        };
      });
      if (subscription.countBySeverity) {
        // The live hub's severity count, over the same filtered set (type facet included).
        const bySeverity = new Map<string, number>();
        for (const r of rows) bySeverity.set(r.severity, (bySeverity.get(r.severity) ?? 0) + 1);
        const severityCounts = [...bySeverity].map(([severity, count]) => ({ severity, count }));
        sink.next({ alarms: [], total: rows.length, severityCounts });
        return;
      }
      if (subscription.countByDeviceType) {
        // The live hub's count read, over the same filtered set: per (type, severity).
        const counts = new Map<string, AlarmTypeCount>();
        for (const r of rows) {
          const deviceType = SYNTHETIC_DEVICE_TYPES[r.originatorToken ?? ''];
          if (!deviceType) continue;
          const key = `${deviceType.token}/${r.severity}`;
          const prior = counts.get(key);
          counts.set(key, { deviceType, severity: r.severity, count: (prior?.count ?? 0) + 1 });
        }
        const typeCounts = [...counts.values()];
        sink.next({ alarms: [], total: typeCounts.reduce((n, c) => n + c.count, 0), typeCounts });
        return;
      }
      const inRange = subscription.window ? rows.filter((r) => alarmOverlaps(r, subscription.window!, now)) : rows;
      sink.next({ alarms: inRange.slice(0, subscription.pageSize), total: inRange.length });
    };

    emit();
    const timer = setInterval(emit, this.intervalMs);
    this.timers.add(timer);
    return () => {
      if (this.timers.delete(timer)) clearInterval(timer);
    };
  }

  // subscribeCommands emits a synthetic command history for preview so a command-button
  // shows a populated, lifecycle-varied list (and a bound target device, so its Send
  // control renders). Re-emits on the same cadence with advancing queued times. Scope
  // (datasource) is ignored — preview never resolves a device. Returns whole snapshots,
  // matching the live hub's contract.
  subscribeCommands(subscription: CommandSubscription, sink: CommandStreamSink): () => void {
    const emit = (): void => {
      const now = Date.now();
      const commands: CommandRow[] = SYNTHETIC_COMMANDS.map((c, i) => {
        const queued = new Date(now - i * 20_000).toISOString();
        // respondedTime is NOT "terminal" — it is "the DEVICE answered", which is a
        // narrower thing. TIMEOUT, EXPIRED and CANCELLED are all terminal with nothing
        // ever coming back from the device, so stamping them with a response time would
        // teach an author's layout to expect a value the live hub never supplies.
        const answered = c.status === 'SUCCESSFUL' || c.status === 'FAILED';
        return {
          token: `syn-command-${i}`,
          name: c.name,
          status: c.status,
          payload: c.payload,
          responsePayload: c.responsePayload,
          error: c.error,
          queuedTime: queued,
          // Likewise: only a command that actually reached a device has a sentTime. QUEUED,
          // HELD and PARKED never did, and neither did the cancelled one (called off while
          // held).
          sentTime: c.dispatched ? queued : null,
          respondedTime: answered ? queued : null,
        };
      });
      const inRange = subscription.window ? commands.filter((c) => commandInRange(c, subscription.window!, now)) : commands;
      sink.next({
        deviceToken: SYNTHETIC_COMMAND_DEVICE,
        commands: inRange.slice(0, subscription.pageSize),
        total: inRange.length,
      });
    };

    emit();
    const timer = setInterval(emit, this.intervalMs);
    this.timers.add(timer);
    return () => {
      if (this.timers.delete(timer)) clearInterval(timer);
    };
  }

  // subscribeLocations emits a synthetic position snapshot for preview so a map shows a
  // populated, representative fleet before any device has reported one. Scope
  // (datasource) is ignored — preview never resolves a device — except that one device is one
  // marker, where readLocationHistory's path ends. The LOCATION SERIES
  // is honored: a selector that names none gets the empty snapshot, exactly as the live
  // hub gives it, so an author who has not bound the map sees preview agree with
  // production rather than paper over the omission with fake markers.
  //
  // Preview NEVER reports `forbidden`: it reaches no backend, so there is no authority
  // to be refused, and inventing a permission state would show an author a wall their
  // viewers may not actually hit.
  subscribeLocations(subscription: LocationSubscription, sink: LocationStreamSink): () => void {
    if (!subscription.datasource?.location) {
      sink.next({ kind: 'positions', deviceTokens: [], locations: [] });
      return () => {};
    }

    const { datasource } = subscription;
    const shown = datasource.kind === 'device'
      ? [{ ...previewHome(datasource.deviceToken), deviceToken: datasource.deviceToken }] : SYNTHETIC_LOCATIONS;
    const emit = (): void => {
      const now = Date.now();
      const locations: LocationSample[] = shown.map((l, i) => ({
        id: `syn-location-${i}`,
        deviceToken: l.deviceToken,
        latitude: l.latitude,
        longitude: l.longitude,
        elevation: l.elevation,
        accuracy: l.accuracy,
        speed: l.speed,
        heading: l.heading,
        occurredTime: new Date(now - i * 30_000).toISOString(),
      }));
      sink.next({
        kind: 'positions',
        deviceTokens: locations.map((l) => l.deviceToken),
        locations,
      });
    };

    emit();
    const timer = setInterval(emit, this.intervalMs);
    this.timers.add(timer);
    return () => {
      if (this.timers.delete(timer)) clearInterval(timer);
    };
  }

  // A loop around the previewed device's position over the range, with one stretch of silence in it, so
  // an author sees what a break in the path looks like.
  async readLocationHistory(deviceToken: string, bounds: { startTime: string; endTime: string }) {
    const home = previewHome(deviceToken);
    const from = Date.parse(bounds.startTime);
    const step = (Date.parse(bounds.endTime) - from) / 120;
    const locations: LocationSample[] = [];
    for (let i = 0; i <= 120; i++) {
      if (i > 70 && i < 100) continue;
      const angle = (2 * Math.PI * i) / 120;
      locations.push({
        ...home, id: `syn-trip-${i}`, deviceToken, occurredTime: new Date(from + i * step).toISOString(),
        latitude: home.latitude! + 0.01 * Math.sin(angle), longitude: home.longitude! + 0.015 * (Math.cos(angle) - 1),
        speed: 9, heading: (360 - (angle * 180) / Math.PI) % 360,
      });
    }
    return { locations, truncated: false };
  }

  // isDatasourceAvailable — preview always resolves data (it generates it), so every
  // datasource is "available"; an author previewing a template never sees the
  // deleted-device state.
  async isDatasourceAvailable(): Promise<boolean> {
    return true;
  }

  // ── WidgetActions (preview stubs) ────────────────────────────────────────
  // Preview shows action controls (so an author sees the real layout), so can() is
  // always true; the actions themselves are no-ops — preview never mutates the backend.
  can(): boolean {
    return true;
  }

  async acknowledgeAlarm(): Promise<void> {
    // no-op in preview
  }

  async clearAlarm(): Promise<void> {
    // no-op in preview
  }

  async sendCommand(): Promise<CommandDispatch> {
    // no-op in preview — return a stub dispatch token so the widget's optimistic UI works.
    // Preview never refuses: there is no enqueue gate behind it to decide a rejection,
    // and inventing one would be a verdict nothing actually reached.
    return { status: 'sent', token: 'syn-dispatch' };
  }

  async rawMeasurementValues(
    _deviceToken: string,
    name: string,
    bounds: Pick<HistoryWindow, 'startTime' | 'endTime'>,
  ): Promise<{ values: number[]; truncated: boolean }> {
    const start = Date.parse(bounds.startTime);
    const end = Date.parse(bounds.endTime);
    const walk = new Map<string, number>();
    const values = Array.from({ length: 120 }, (_, i) => this.valueFor(name, start + (end - start) * i / 119, walk));
    return { values, truncated: false };
  }

  // bucketMeasurements answers with ONE bucket per measurement spanning the window, folded from a
  // synthetic reading per interval, so a preview stat reads something the waveform actually did
  // (a minimum and maximum inside [min, max]).
  async bucketMeasurements(datasource: DatasourceSelector, window: HistoryWindow): Promise<MeasurementBucket[]> {
    const names = datasource.measurements.length > 0 ? datasource.measurements : [DEFAULT_NAME];
    // A preview fleet's devices are out of phase with each other, as in subscribeMembers, and draw
    // three waves over the window: at the live pace every bucket would average to the same value.
    const member = datasource.kind === 'device' && datasource.deviceToken.startsWith('synthetic-') ? datasource.deviceToken : undefined;
    const seriesOf = (name: string) => (member ? `${member}/${name}` : name);
    const from = Date.parse(window.startTime);
    const to = Date.parse(window.endTime);
    const pace = member ? (3 * this.periodMs) / Math.max(1, to - from) : 1;
    // A window asked in buckets narrower than itself (a history table, a trend) gets one bucket per
    // interval, aligned on the epoch as the store's are; one as wide as the window gets the single
    // bucket below.
    const width = window.intervalSeconds * 1000;
    const daily = window.intervalSeconds === 86_400;
    // Each earlier day sits a little higher or lower, so a comparison with past days has something to show.
    const daysAgo = Math.max(0, Math.round((Date.now() - to) / 86_400_000));
    const drift = daysAgo === 0 ? 0 : 12 * Math.sin(daysAgo * 2);
    if (daily || (width > 0 && width < to - from)) {
      // Past the cap the OLDEST buckets go: a table lists newest first and a trend ends at now, so the
      // preview keeps the end of the window, as the screen does.
      const aligned = Math.floor(from / width) * width;
      const total = daily ? Math.floor((to - aligned) / width) + 1 : Math.ceil((to - aligned) / width);
      const count = Math.min(total, MAX_PREVIEW_BUCKETS);
      const first = aligned + (total - count) * width;
      return names.flatMap((name) => {
        const walk = new Map<string, number>();
        return Array.from({ length: count }, (_, i) => {
          const start = first + i * width;
          // Six instants inside the bucket, never the next bucket's start.
          const sampleStart = daily ? Math.max(start, from) : start;
          const sampleEnd = daily ? Math.min(start + width, to) : start + width;
          const values = Array.from({ length: 6 }, (_v, j) => this.valueFor(seriesOf(name), (sampleStart + (sampleEnd - sampleStart) * j / 6) * pace, walk) + drift);
          const sum = values.reduce((a, v) => a + v, 0);
          return { bucketStart: new Date(start).toISOString(), name, avg: sum / values.length, min: Math.min(...values), max: Math.max(...values), sum, count: values.length };
        });
      });
    }
    return names.map((name) => {
      const walk = new Map<string, number>();
      const values = Array.from({ length: 120 }, (_, i) => this.valueFor(name, from + ((to - from) * i) / 119, walk));
      const sum = values.reduce((a, v) => a + v, 0);
      return {
        bucketStart: window.startTime,
        name,
        avg: sum / values.length,
        min: Math.min(...values),
        max: Math.max(...values),
        sum,
        count: values.length,
      };
    });
  }

  // A preview fleet: a handful of fabricated devices, each out of phase with the others (the
  // series is keyed by device and name together), and one that never reports its second
  // measurement, so a table previews its "does not report this" cell. An unbound slot has no
  // members, as in the live hub.
  private previewMembers(datasource: DatasourceSelector): MemberRef[] {
    if (datasource.kind === 'unbound') return [];
    return Array.from({ length: 5 }, (_, i) => ({ token: `synthetic-${i + 1}`, name: `Unit ${i + 1}` }));
  }

  // Each measurement's reading at the end of the window, or now. A device's names differ by a few
  // seconds, as they do when a device sends them in separate messages.
  async latestMeasurements(deviceToken: string, measurements: readonly string[], bounds?: { endTime: string }): Promise<MeasurementSample[]> {
    const end = bounds ? Date.parse(bounds.endTime) : Date.now();
    return measurements.map((name, i) => {
      const at = end - i * 2000;
      return {
        id: `syn-l-${deviceToken}-${name}`, deviceToken, eventType: 0, occurredTime: new Date(at).toISOString(),
        name, value: this.valueFor(`${deviceToken}/${name}`, at, new Map()), classifier: null,
      };
    });
  }

  async readMembers(datasource: DatasourceSelector): Promise<MemberRoster> {
    const members = this.previewMembers(datasource);
    return { members, total: members.length, unbound: datasource.kind === 'unbound' };
  }

  subscribeMembers(datasource: DatasourceSelector, sink: MemberSink): () => void {
    const members = this.previewMembers(datasource);
    const names = datasource.measurements.length > 0 ? datasource.measurements : [DEFAULT_NAME];
    const walk = new Map<string, number>();
    let seq = 0;
    const emit = (token: string, tMs: number): void => {
      // One member never reports past its first measurement.
      for (const name of token === 'synthetic-4' ? names.slice(0, 1) : names) {
        sink.next({
          id: `syn-m-${seq++}`,
          deviceToken: token,
          eventType: 0,
          occurredTime: new Date(tMs).toISOString(),
          name,
          value: this.valueFor(`${token}/${name}`, tMs, walk),
          classifier: null,
        });
      }
    };
    sink.roster({ members, total: members.length, unbound: datasource.kind === 'unbound' });
    for (const m of members) emit(m.token, Date.now());
    const timer = setInterval(() => {
      for (const m of members) emit(m.token, Date.now());
    }, this.intervalMs);
    this.timers.add(timer);
    return () => {
      if (this.timers.delete(timer)) clearInterval(timer);
    };
  }

  // A preview fleet's connectivity: three online, one offline (silent for hours) and one that never
  // reported, with no state row, so every state a presence widget draws is previewed. Last-active
  // times are offsets from now, so the preview always reads as just-seen for the online ones.
  subscribePresence(datasource: DatasourceSelector, sink: PresenceSink): () => void {
    // A device is its own roster of one; a group is the preview fleet.
    const members = datasource.kind === 'device' ? [{ token: datasource.deviceToken, name: null }] : this.previewMembers(datasource);
    sink.roster({ members, total: members.length, unbound: datasource.kind === 'unbound' });
    const emit = (): void => {
      const now = Date.now();
      const states: DevicePresence[] = [];
      members.forEach((m, i) => {
        if (m.token === 'synthetic-5') return; // never reported: no state row
        const offline = m.token === 'synthetic-4';
        states.push({
          deviceToken: m.token,
          active: !offline,
          lastActivityTime: new Date(now - (offline ? 2 * 3600_000 : (i + 1) * 20_000)).toISOString(),
          inactivityTimeout: 600,
        });
      });
      sink.next(states);
    };
    emit();
    const timer = setInterval(emit, this.intervalMs);
    this.timers.add(timer);
    return () => {
      if (this.timers.delete(timer)) clearInterval(timer);
    };
  }

  // A preview has no history to read: its members report the moment they are subscribed, so the
  // seed settles empty and the live feed alone fills the cells.
  async readMemberSeeds(
    deviceTokens: readonly string[],
    _plan: MemberSeedPlan,
    onSeed: (deviceToken: string, seed: MemberSeed | null) => void,
  ): Promise<void> {
    for (const token of deviceTokens) onSeed(token, { latest: {}, observed: [] });
  }

  // disposeAll stops every live stream (e.g. when preview is turned off). Individual
  // widget disposers already clear their own timer; this is the belt-and-braces
  // teardown for the whole source.
  disposeAll(): void {
    for (const timer of this.timers) clearInterval(timer);
    this.timers.clear();
  }

  // `series` is a measurement, or a member and its measurement as `member/measurement`.
  private valueFor(series: string, tMs: number, walk: Map<string, number>): number {
    const value = this.waveform(series, tMs, walk);
    if (!this.onOff.some((name) => series === name || series.endsWith(`/${name}`))) return value;
    return value >= (this.min + this.max) / 2 ? 1 : 0;
  }

  private waveform(name: string, tMs: number, walk: Map<string, number>): number {
    const span = this.max - this.min;
    const phase = (hashName(name) % 1000) / 1000; // 0..1 of a cycle
    switch (this.generator) {
      case 'ramp': {
        // Sawtooth: fraction of the period (offset per name), rising min→max.
        const frac = ((tMs / this.periodMs + phase) % 1 + 1) % 1;
        return this.min + span * frac;
      }
      case 'random-walk': {
        const prev = walk.get(name) ?? this.min + span / 2;
        const next = clamp(prev + (Math.random() - 0.5) * span * 0.1, this.min, this.max);
        walk.set(name, next);
        return next;
      }
      case 'sine':
      default: {
        const angle = 2 * Math.PI * (tMs / this.periodMs + phase);
        return this.min + span * (0.5 + 0.5 * Math.sin(angle));
      }
    }
  }
}
