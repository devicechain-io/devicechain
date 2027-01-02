// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A building on a dashboard: its floors, rooms and devices with what they report, as the person looking at
// the board may see them. The saved board holds the building's ID and a title and nothing else; every name,
// outline and place is read when the board is open. Each room is a drawing of its own, because the space
// between two rooms would tell of rooms that are not shown. The list says everything the drawings do.
import type { WidgetDataSource } from '@devicechain/dashboards';
import {
  css, fontVar, formatDateTime, formatValue, optString, spaceVar, useElementSize, useSeverityColors, useWidgetTimeRange, useWidgetTimeZone,
  WidgetFrame, type WidgetProps,
} from '@devicechain/widget-sdk';
import { useContext, useMemo, useState, type CSSProperties, type ReactNode } from 'react';

import { alarmStrings } from '../alarm-strings';
import { useBuilding, useRoomDevices, type RoomDevice } from '../building-feed';
import { buildingStrings } from '../building-strings';
import { settled, toDevice, toFloor, toRoom, type FloorSelection } from '../building/floor-selection';
import { areaOf, fitted, NO_PICTURE, scaleBar, toPixels, toScreen } from '../building/plan-geometry';
import { floorsOf, MAX_READ, placementsOf, shownReading } from '../building/room-view';
import { Button } from '../controls/base';
import { Tooltip } from '../controls/tooltip';
import { placeLabel, type LabelRect } from '../image-layout';
import { LevelEmpty } from '../level-readout';
import { useViewer } from '../use-viewer';
import { WidgetDataSourceContext } from '../widget-data-source';
import { severityColor } from './severity';

const MARK = 24;
/** From this width the list stands beside the drawings, at the ordinary text size. */
const WIDE = 620;

export function Building({ widget }: WidgetProps<null>) {
  const hub = useContext(WidgetDataSourceContext);
  const token = optString(widget.options, 'buildingToken')?.trim() || undefined;
  const viewer = useViewer(hub, token);
  const words = buildingStrings();
  const title = optString(widget.options, 'title') || words.title;
  if (!token || !hub?.readBuilding) return <WidgetFrame title={title}><LevelEmpty message={token ? words.offline : words.choose} /></WidgetFrame>;
  return <LiveBuilding key={viewer} hub={hub} token={token} title={title} />;
}

type Ready = Extract<ReturnType<typeof useBuilding>, { status: 'ready' }>;

function LiveBuilding({ hub, token, title }: { hub: WidgetDataSource; token: string; title: string }) {
  const state = useBuilding(hub, token, useWidgetTimeRange()?.paused === true);
  return (
    <WidgetFrame title={title} subtitle={state.status === 'ready' ? state.view.name : undefined}>
      {({ size, scale }) => (state.status === 'ready'
        ? <Floors hub={hub} building={state} wide={size.width >= WIDE * scale} />
        : <div role="status" data-building-state={state.status} style={{ height: '100%' }}><LevelEmpty message={buildingStrings()[state.status]} /></div>)}
    </WidgetFrame>
  );
}

const small: CSSProperties = { fontSize: fontVar('sm'), color: css('muted-foreground'), margin: 0, overflowWrap: 'anywhere' };
const heading: CSSProperties = { fontSize: fontVar('md'), fontWeight: 600, margin: 0, overflowWrap: 'anywhere' };
const row: CSSProperties = {
  display: 'flex', alignItems: 'center', gap: spaceVar(2), width: '100%', minHeight: 28, textAlign: 'start', border: 0,
  background: 'transparent', fontSize: fontVar('md'), padding: `${spaceVar(1)} ${spaceVar(2)}`, overflowWrap: 'anywhere',
};
const picked: CSSProperties = { background: `color-mix(in srgb, ${css('primary')} 14%, transparent)` };

function Notice({ children }: { children: ReactNode }) {
  return <p style={{ ...small, border: `1px solid ${css('border')}`, borderRadius: 6, padding: spaceVar(2) }}>{children}</p>;
}

function Floors({ hub, building: { view, areaNames, deviceNames }, wide }: { hub: WidgetDataSource; building: Ready; wide: boolean }) {
  const words = buildingStrings();
  const window = useWidgetTimeRange()?.absolute !== undefined;
  const zone = useWidgetTimeZone();
  const floors = useMemo(() => floorsOf(view, areaNames, words), [view, areaNames, words]);
  const placements = useMemo(() => placementsOf(view), [view]);
  const spots = useMemo(() => placements.map(({ deviceToken, floorKey, roomKey }) => ({ token: deviceToken, floor: floorKey, room: roomKey })), [placements]);
  const several = floors.length > 1;
  const [wanted, choose] = useState<FloorSelection | null>(null);
  const chosen = settled(wanted, floors, spots);
  const floor = floors.find(({ key }) => key === chosen.floor)!;
  const live = useRoomDevices(hub, placements, deviceNames, chosen, several);

  return (
    <div role="region" aria-label={view.name} tabIndex={0} data-building-state="ready" style={{ height: '100%', overflow: 'auto', color: css('foreground') }}>
      <div style={{ display: 'grid', gap: spaceVar(3), paddingBottom: spaceVar(1) }}>
        {window && <Notice>{words.held(live.heldSince === null ? undefined : formatDateTime(new Date(live.heldSince).toISOString(), zone))}</Notice>}
        {view.positionWithheld && <Notice>{words.withheld}</Notice>}
        {!live.mayRead && <Notice>{words.noReadingRight}</Notice>}
        {live.alarms === 'forbidden' ? <Notice>{words.noAlarmRight}</Notice>
          : live.alarms === 'failed' ? <Notice>{words.alarmsFailed}</Notice>
            : live.alarms?.complete === false && <Notice>{words.alarmsPartial}</Notice>}
        {live.crowded && live.mayRead && <Notice>{(live.crowdedFloor ? words.crowdedFloor : words.crowded)(MAX_READ)}</Notice>}
        {several && (
          <div role="group" aria-label={words.floors} style={{ display: 'flex', flexWrap: 'wrap', gap: spaceVar(1), maxHeight: '9rem', overflow: 'auto' }}>
            {floors.map(({ key, name }) => {
              const alarm = live.alarmsOn.get(key);
              return (
                <Button key={key} aria-pressed={key === floor.key} aria-label={[name, alarm && words.floorAlarms(alarm.count)].filter(Boolean).join(', ')} onClick={() => choose(toFloor(key))}
                  style={{ display: 'inline-flex', alignItems: 'center', gap: spaceVar(1), minHeight: 28, fontSize: fontVar('md'), ...(key === floor.key && { background: css('primary'), color: css('primary-foreground'), borderColor: css('primary') }) }}>
                  {name}{alarm && <span aria-hidden data-floor-alarm="" style={{ fontWeight: 700 }}>!</span>}
                </Button>
              );
            })}
          </div>
        )}
        <div style={{ display: 'grid', alignItems: 'start', gap: spaceVar(4), gridTemplateColumns: wide ? 'minmax(0, 1fr) minmax(15rem, 34%)' : 'minmax(0, 1fr)' }}>
          <div style={{ display: 'grid', gap: spaceVar(2), minWidth: 0 }}>
            {floor.rooms.length > 1 && <p style={small}>{words.roomsApart}</p>}
            <div style={{ display: 'grid', alignItems: 'start', gap: spaceVar(3), gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 13rem), 1fr))' }}>
              {floor.rooms.map((room) => (
                <section key={room.key} aria-label={room.name} data-room-drawing="" style={{ minWidth: 0 }}>
                  <p style={heading}>{room.name}</p>
                  <RoomDrawing room={room} devices={live.devices.filter((device) => device.room === room.key && device.floor === floor.key)} chosen={chosen}
                    onRoom={() => choose(toRoom(chosen, floor.key, room.key))} onDevice={(device) => choose(toDevice(chosen, device))} />
                </section>
              ))}
            </div>
          </div>
          <section aria-label={words.list} style={{ display: 'grid', gap: spaceVar(2), minWidth: 0 }}>
            <p style={heading}>{words.list}</p>
            {floors.map((each) => (
              <section key={each.key} aria-label={each.name}>
                {several && <p style={{ ...small, fontWeight: 600, borderBottom: `1px solid ${css('border')}` }}>{each.name}</p>}
                {each.rooms.map((room) => {
                  const inside = live.devices.filter((device) => device.room === room.key && device.floor === each.key);
                  const on = chosen.room === room.key && chosen.floor === each.key && !chosen.device;
                  return (
                    <section key={room.key} aria-label={room.name}>
                      <Button aria-pressed={on} onClick={() => choose(toRoom(chosen, each.key, room.key))} style={{ ...row, fontWeight: 600, ...(on && picked) }}>
                        <span style={{ flex: 1, minWidth: 0 }}>{room.name}</span>
                        <span style={{ ...small, fontWeight: 400, flexShrink: 0 }}>{words.devices(inside.length)}</span>
                      </Button>
                      {inside.length > 0 && (
                        <ul style={{ listStyle: 'none', margin: 0, padding: 0 }}>
                          {inside.map((device) => <DeviceRow key={device.token} device={device} chosen={device.token === chosen.device} onChoose={() => choose(toDevice(chosen, device))} />)}
                        </ul>
                      )}
                    </section>
                  );
                })}
              </section>
            ))}
          </section>
        </div>
      </div>
    </div>
  );
}

const readingText = ({ value, textValue }: { value: number | null; textValue?: string | null }) => (value !== null ? formatValue(value) : textValue ?? '—');

function stateText({ state, readings, unread }: RoomDevice): string {
  const words = buildingStrings();
  if (state !== 'silent' || Array.isArray(readings)) return words.state[state];
  // Without an answer nothing is said about the device.
  return readings || unread ? words.notRead : words.loading;
}

/** The state by shape and sign as well as by colour: square "!" alarm, round "!" warning, full dot reporting, dashed "?" silent. */
function Mark({ device: { state, alarms } }: { device: RoomDevice }) {
  const colors = useSeverityColors();
  const silent = state === 'silent';
  return (
    <span aria-hidden data-state-mark={state} style={{
      display: 'inline-flex', alignItems: 'center', justifyContent: 'center', boxSizing: 'border-box', width: MARK, height: MARK, flexShrink: 0,
      border: `2px ${silent ? 'dashed' : 'solid'} ${silent ? css('muted-foreground') : css('card')}`, borderRadius: state === 'alarm' ? 5 : '50%',
      background: alarms.length > 0 ? severityColor(colors, alarms[0].severity) : silent ? css('card') : css('primary'),
      color: silent ? css('foreground') : css('card'), fontSize: fontVar('sm'), fontWeight: 700, lineHeight: 1,
    }}>
      {silent ? '?' : alarms.length > 0 ? '!' : <span style={{ width: 8, height: 8, borderRadius: '50%', background: 'currentColor' }} />}
    </span>
  );
}

function DeviceRow({ device, chosen, onChoose }: { device: RoomDevice; chosen: boolean; onChoose: () => void }) {
  const words = buildingStrings();
  const zone = useWidgetTimeZone();
  const reading = shownReading(device);
  return (
    <li>
      <Button aria-pressed={chosen} aria-expanded={chosen} onClick={onChoose} style={{ ...row, ...(chosen && picked) }}>
        <Mark device={device} />
        <span style={{ flex: 1, minWidth: 0 }}>
          <span style={{ display: 'block' }}>{device.name}</span>
          <span style={{ ...small, display: 'block' }}>{stateText(device)}{reading && ` · ${formatDateTime(reading.occurredTime, zone)}`}</span>
        </span>
        {reading && (
          <span style={{ maxWidth: '40%', textAlign: 'end' }}>
            <span style={{ display: 'block', fontVariantNumeric: 'tabular-nums' }}>{readingText(reading)}</span>
            <span style={{ ...small, display: 'block' }}>{reading.name}</span>
          </span>
        )}
      </Button>
      {chosen && (
        <div data-chosen-device="" style={{ display: 'grid', gap: spaceVar(1), padding: spaceVar(2), marginInlineStart: spaceVar(4), fontSize: fontVar('md') }}>
          {device.alarms.map((alarm) => (
            <p key={alarm.token} style={{ margin: 0, overflowWrap: 'anywhere' }}>
              <strong>{alarmStrings().severity[alarm.severity] ?? alarm.severity}</strong> {alarm.alarmName || alarm.alarmKey} <span style={small}>{formatDateTime(alarm.raisedTime, zone)}</span>
            </p>
          ))}
          {device.readings === 'failed' ? <p style={small}>{words.readingsFailed}</p>
            : device.readings?.length === 0 ? <p style={small}>{words.noReadings}</p>
              : device.readings?.map((each) => (
                <div key={each.name} style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', columnGap: spaceVar(3) }}>
                  <span style={{ ...small, fontSize: fontVar('md'), minWidth: 0 }}>{each.name}</span>
                  <span style={{ fontVariantNumeric: 'tabular-nums' }}>{readingText(each)} <span style={small}>{formatDateTime(each.occurredTime, zone)}</span></span>
                </div>
              ))}
        </div>
      )}
    </li>
  );
}

const UNMEASURED = { width: 320, height: 220 };

interface DrawingProps {
  room: ReturnType<typeof floorsOf>[number]['rooms'][number];
  devices: RoomDevice[];
  chosen: FloorSelection;
  onRoom: () => void;
  onDevice: (device: RoomDevice) => void;
}

/** One room, as large as its place allows, with a scale and a mark for every device whose position may be seen. */
function RoomDrawing({ room, devices, chosen, onRoom, onDevice }: DrawingProps) {
  const zone = useWidgetTimeZone();
  const colors = useSeverityColors();
  const [stage, measured] = useElementSize<HTMLDivElement>();
  const box = measured.width > 0 && measured.height > 0 ? measured : UNMEASURED;
  const pixels = room.polygon.map(({ x, y }) => toPixels(NO_PICTURE, [x, y]));
  const area = areaOf(pixels);
  const drawing = { width: box.width, height: Math.max(1, box.height - 28) };
  const view = fitted(area, drawing);
  const bar = scaleBar(view.scale / NO_PICTURE.metresPerPixel, box.width * 0.3);
  const pins = devices.flatMap((device) => {
    if (!device.point) return [];
    const [left, top] = toScreen(view, toPixels(NO_PICTURE, [device.point.x, device.point.y]));
    return [{ device, left, top }];
  });
  const taken: LabelRect[] = pins.map(({ left, top }) => ({ left: left - 15, top: top - 15, width: 30, height: 30 }));
  const isChosen = chosen.room === room.key;
  const alarm = devices.find((device) => device.state === 'alarm');
  return (
    <div ref={stage} data-room-plan="" style={{ position: 'relative', width: '100%', minHeight: 140, maxHeight: 320, overflow: 'clip', aspectRatio: area.width / area.height }}>
      <svg aria-hidden="true" width={box.width} height={box.height} style={{ position: 'absolute', inset: 0 }}>
        <polygon points={pixels.map((corner) => toScreen(view, corner).join(',')).join(' ')} onClick={onRoom} strokeWidth={isChosen ? 3 : 2}
          style={{ cursor: 'pointer', fill: alarm ? severityColor(colors, alarm.alarms[0].severity) : isChosen ? css('primary') : css('muted'), fillOpacity: alarm || isChosen ? 0.18 : 1, stroke: isChosen ? css('primary') : css('muted-foreground') }} />
        <g transform={`translate(${view.left + 4} ${box.height - 8})`} style={{ stroke: css('foreground'), fill: 'none' }}>
          <path d={`M.5 -6v6h${bar.width}v-6`} />
          <text x={bar.width + 8} data-room-scale="" style={{ stroke: 'none', fill: css('foreground'), fontSize: fontVar('sm') }}>{metresText(bar.metres)}</text>
        </g>
      </svg>
      <div role="group" aria-label={room.name}>
        {pins.map(({ device, left, top }) => {
          const reading = shownReading(device);
          // The value first: a long name is what gets cut.
          const text = reading && `${readingText(reading)} ${reading.name}`;
          const label = text && placeLabel(left, top, drawing, taken, 15, 1, { width: Math.min(168, 20 + 7.5 * text.length) });
          if (label) taken.push(label);
          const said = [device.name, room.name, stateText(device), text && `${text}, ${formatDateTime(reading.occurredTime, zone)}`].filter(Boolean).join(', ');
          const on = chosen.device === device.token;
          return (
            <span key={device.token}>
              {label && (
                <span aria-hidden data-pin-label="" style={{ position: 'absolute', ...label, display: 'flex', alignItems: 'center', justifyContent: 'center', pointerEvents: 'none' }}>
                  <span style={{ maxWidth: '100%', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', borderRadius: 99, border: `1px solid ${css('border')}`, background: css('card'), color: css('foreground'), padding: '1px 8px', fontSize: fontVar('sm') }}>{text}</span>
                </span>
              )}
              <Tooltip text={said}>
                <Button aria-pressed={on} aria-label={said} aria-description="" data-pin={device.token} onClick={() => onDevice(device)}
                  style={{ position: 'absolute', left, top, transform: 'translate(-50%, -50%)', width: MARK, height: MARK, padding: 0, border: 0, borderRadius: '50%', background: 'transparent', boxShadow: on ? `0 0 0 3px ${css('foreground')}` : undefined }}>
                  <Mark device={device} />
                </Button>
              </Tooltip>
            </span>
          );
        })}
      </div>
    </div>
  );
}

const metresText = (metres: number) => new Intl.NumberFormat(document.documentElement.lang || undefined, { style: 'unit', unit: 'meter' }).format(metres);
