// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// All floors of a building in 3D: pulled apart, or as they stand with the floors above the chosen one
// taken off. The picture itself is hidden from screen readers; the floor picker and the list beside it
// say the same as text. Markers and floor names are real buttons that lie over the picture.
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Maximize, RotateCcw, RotateCw, ZoomIn, ZoomOut } from 'lucide-react';
import { openStage, useDark, useReducedMotion, type StageLoss } from '@devicechain/host-widgets/viewport3d';
import { IconButton } from '@/components/ui/icon-button';
import { LoadingState } from '@/components/ui/loading-state';
import { ToggleButton } from '@/components/ui/toggle-button';
import { useIsMobile } from '@/lib/hooks/use-mobile';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/buildings';
import { DeviceMark } from '../DeviceMark';
import { holds } from '../rings';
import { EquipmentMark } from '../EquipmentRows';
import { byElevation, toDevice, toEquipment, toFloor, toRoom, type FloorSelection } from '../floor-selection';
import type { DeviceState } from '../live';
import { equipmentText, lookOf, pipeBetween, pipePath, spokenEquipment, type LiveEquipment, type LivePiece, type LivePipe } from '../live-equipment';
import { readingText, shownReading, spokenDevice, type PlanDevice } from '../plan-device';
import { DESKTOP, PHONE, extentOf, isCovered, isShown, marksOf, middleOf, toWorld, type StackFloor, type StackKind } from './geometry';
import { paletteOf, type Palette } from './palette';
import type { Frame, StackStage } from './scene';

export interface StackViewProps {
  floors: readonly StackFloor[];
  devices: readonly PlanDevice[];
  equipment: readonly LiveEquipment[];
  pipes?: readonly LivePipe[];
  kind: StackKind;
  chosen: FloorSelection;
  onSelect: (selection: FloorSelection) => void;
  /** The view cannot be shown, or not any more. */
  onUnavailable: (why: StageLoss) => void;
}

const TURN = Math.PI / 12;
const TILT = Math.PI / 24;
const KEYS: Record<string, [number, number]> = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, 1], ArrowDown: [0, -1] };
/** A reading beside a marker is for the few that matter; the list has all of them. */
const MOST_READINGS = 8;
/** So many names of equipment, or fewer on a phone, leave the bodies themselves to be seen. */
const MOST_TAGS = 12;
const NONE: readonly never[] = [];

export function StackView({ floors: given, devices, equipment, pipes = NONE, kind, chosen, onSelect, onUnavailable }: StackViewProps) {
  const { t } = useTranslation('buildings');
  const root = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const stage = useRef<StackStage>(undefined);
  const frame = useRef<Frame>(undefined);
  const dark = useDark(root);
  const still = useReducedMotion();
  const limits = useIsMobile() ? PHONE : DESKTOP;
  const [ready, setReady] = useState(false);
  const [palette, setPalette] = useState<Palette>();

  // The plan is read again every minute. The same floors stay the same array, so nothing is built again.
  const said = useMemo(() => JSON.stringify(given.map(({ key, name, short, order, z, height, rooms }) => ({ key, name, short, order, z, height, rooms: rooms.map((r) => ({ key: r.key, name: r.name, polygon: r.polygon })) }))), [given]);
  const floors = useMemo(() => byElevation(JSON.parse(said) as StackFloor[]), [said]);
  const extent = useMemo(() => extentOf(floors), [floors]);
  const at = useMemo(() => new Map(floors.map(({ key }, i) => [key, i])), [floors]);
  const top = at.get(chosen.floor) ?? 0;

  const { pins, dots, unmarked } = marksOf(devices, floors, kind, chosen, limits);
  const alarms = new Map<string, 'alarm' | 'warning'>();
  const troubled = new Map<string, { count: number; worst: 'alarm' | 'warning' }>();
  // Also devices whose place is withheld: the room they are in and their alarm are no secret, only where they stand
  // is. The list names them with both.
  for (const { state, room, floor } of devices) {
    if ((state !== 'alarm' && state !== 'warning') || room === null || floor === null) continue;
    if (alarms.get(room) !== 'alarm') alarms.set(room, state);
    const sofar = troubled.get(floor);
    troubled.set(floor, { count: (sofar?.count ?? 0) + 1, worst: sofar?.worst === 'alarm' ? 'alarm' : state });
  }
  const roomNames = new Map(floors.flatMap(({ rooms }) => rooms.map(({ key, name }) => [key, name] as const)));
  const named = useMemo(() => floors[top]?.rooms.flatMap(({ key, name, polygon }) => {
    const middle = middleOf(polygon);
    return middle ? [{ key, name, middle, polygon }] : [];
  }).slice(0, 60) ?? [], [floors, top]);
  const loud = pins.filter((d) => d.token === chosen.device || d.state === 'alarm' || d.state === 'warning').slice(0, MOST_READINGS);

  // Without a place it is in the list alone.
  const bodies = equipment.flatMap((body) => {
    const { key, floorKey, roomKey, base, yawDegrees, size, fill } = body;
    return base && at.has(floorKey) ? [{ key, kind: body.kind, floorKey, roomKey, base, yawDegrees, size, fill, look: lookOf(body) }] : [];
  });
  const tubes = pipes.flatMap((pipe) => {
    const way = at.has(pipe.floorKey) ? pipePath(pipe, equipment) : null;
    return way ? [{ key: pipe.key, floorKey: pipe.floorKey, way, diameter: pipe.diameter, flow: pipe.flow, look: lookOf(pipe) }] : [];
  });
  const weight = (body: LivePiece) => (body.key === chosen.equipment ? 0 : body.state === 'fault' ? 1 : body.kind === 'pipe' ? 3 : 2);
  const tags = [...equipment.filter(({ base }) => base), ...pipes.filter(({ key }) => tubes.some((tube) => tube.key === key))].filter(({ floorKey }) => floorKey === chosen.floor).sort((a, b) => weight(a) - weight(b)).slice(0, limits === PHONE ? MOST_TAGS / 3 : MOST_TAGS);
  const loudTags = new Set(tags.filter((body) => weight(body) < 2).map(({ key }) => key));

  // ---- What lies over the picture is put in place after each frame, without React.
  const overlay = useRef<() => void>(() => {});
  useLayoutEffect(() => {
    overlay.current = () => {
      const now = frame.current;
      // A frame from before a new version has other floors. The next one comes right after.
      if (!now || now.floors !== floors || !root.current) return;
      const put = (selector: string, place: (element: HTMLElement, key: string) => boolean) => {
        for (const element of root.current!.querySelectorAll<HTMLElement>(`[${selector}]`)) {
          const visible = place(element, element.getAttribute(selector)!);
          element.style.visibility = visible ? 'visible' : 'hidden';
          // Out of sight it must not make the picture wider either.
          if (!visible) element.style.transform = '';
        }
      };
      const devicesOf = new Map(pins.map((d) => [d.token, d]));
      const onPicture = ([left, up]: [number, number]) => left >= 0 && up >= 0 && left <= now.width && up <= now.height;
      const tips: [number, number][] = [];
      put('data-pin', (element, token) => {
        const { point, floor } = devicesOf.get(token)!;
        const i = at.get(floor!)!;
        const spot = now.project([point!.x, point!.y], point!.z, i);
        element.style.transform = `translate(${spot[0]}px,${spot[1]}px)`;
        tips.push(spot);
        const place = toWorld([point!.x, point!.y], now.level(i), extent);
        element.toggleAttribute('data-covered', kind === 'stack' && isCovered(place, now.towards, i, floors.length, now.level, extent));
        return onPicture(spot);
      });
      const names: { x: number; y: number; half: number }[] = [];
      // The chosen floor's name first, then those with an alarm; one that would lie on another stays away.
      const taken: number[] = [];
      const { centre: [cx, cy], width, depth } = extent;
      const edge = (key: string) => {
        const i = at.get(key)!;
        return [[-1, -1], [1, -1], [1, 1], [-1, 1]].map(([x, y]) => now.project([cx + (x * width) / 2, cy + (y * depth) / 2], 0, i)).reduce((a, b) => (b[0] < a[0] ? b : a));
      };
      const labels = [...root.current.querySelectorAll<HTMLElement>('[data-floor]')].map((element) => ({ element, key: element.dataset.floor! }));
      const rank = (key: string) => (key === chosen.floor ? 0 : troubled.has(key) ? 1 : 2);
      for (const { element, key } of labels.sort((a, b) => rank(a.key) - rank(b.key))) {
        const [left, up] = edge(key);
        const free = isShown(at.get(key)!, kind, top) && up > 12 && up < now.height - 12 && taken.every((y) => Math.abs(y - up) > 29);
        if (free) taken.push(up);
        const x = Math.max(4, Math.min(now.width - element.offsetWidth - 4, left - element.offsetWidth - 10));
        if (free) names.push({ x: x + element.offsetWidth / 2, y: up, half: element.offsetWidth / 2 });
        element.style.transform = `translate(${x}px,${up - 14}px)`;
        element.style.visibility = free ? 'visible' : 'hidden';
      }
      // One that would lie on another or on a marker stays away; the list has them all. The chosen one and
      // those at fault come first in the page, and go up over a marker instead.
      put('data-tag', (element, key) => {
        const spot = now.topOf(key);
        if (!spot) return false;
        const half = element.offsetWidth / 2;
        const x = Math.max(half + 4, Math.min(now.width - half - 4, spot[0]));
        let y = spot[1] - 16;
        const onMarker = () => tips.find(([left, up]) => Math.abs(left - x) <= half + 14 && up >= y - 12 && up - 36 <= y + 12);
        if (loudTags.has(key)) for (let tip = onMarker(); tip; tip = onMarker()) y = tip[1] - 50;
        element.style.transform = `translate(${x - half}px,${y - 13}px)`;
        const free = onPicture([spot[0], y]) && !onMarker()
          && (key === chosen.equipment || names.every((other) => Math.abs(other.x - x) > half + other.half + 2 || Math.abs(other.y - y) > 27));
        if (free) names.push({ x, y, half });
        return free;
      });
      put('data-room-name', (element, key) => {
        const { middle, polygon } = named.find((room) => room.key === key)!;
        const spot = now.project(middle, 0, top);
        // Under a marker that would hide it, as long as that is still in the room.
        for (const [x, y] of tips) if (Math.abs(x - spot[0]) < element.offsetWidth / 2 + 12 && y > spot[1] - 6 && y < spot[1] + 42) spot[1] = y + 10;
        const outline = polygon.map(({ x, y }) => now.project([x, y], 0, top));
        const across = outline.map(([x]) => x);
        element.style.transform = `translate(${spot[0]}px,${spot[1]}px) translate(-50%,-50%)`;
        const name = { x: spot[0], y: spot[1], half: element.offsetWidth / 2 };
        const free = onPicture([spot[0] - name.half, spot[1]]) && onPicture([spot[0] + name.half, spot[1]]) && holds(outline, spot) && Math.max(...across) - Math.min(...across) > name.half * 2.8
          && names.every(({ x, y, half }) => Math.abs(x - name.x) > half + name.half || Math.abs(y - name.y) > 20);
        if (free) names.push(name);
        return free;
      });
    };
    overlay.current();
  });

  useLayoutEffect(() => setPalette(paletteOf(root.current!, dark)), [dark]);

  const gone = useRef(onUnavailable);
  useLayoutEffect(() => { gone.current = onUnavailable; });
  const state = palette && { floors, extent, kind, chosen: { floor: chosen.floor, room: chosen.room, equipment: chosen.equipment }, rooms: alarms, dots, bodies, pipes: tubes, palette, limits, motion: !still };
  const latest = useRef(state);
  useLayoutEffect(() => {
    latest.current = state;
    if (state) stage.current?.update(state);
  });
  useEffect(() => {
    const close = openStage<StackStage>(
      canvas.current!,
      () => import('./scene.js').then(({ mount }) => () => mount(canvas.current!, (now) => { frame.current = now; overlay.current(); setReady(true); })),
      (opened) => { stage.current = opened; if (latest.current) opened.update(latest.current); },
      (why) => gone.current(why),
    );
    return () => { stage.current = undefined; frame.current = undefined; close(); };
  }, []);

  // ---- Hands on the building: one turns it, two zoom and move it.
  const fingers = useRef(new Map<number, { x: number; y: number }>());
  const press = useRef<{ x: number; y: number; moved: boolean }>(undefined);
  const spot = (event: PointerEvent) => {
    const edge = event.currentTarget.getBoundingClientRect();
    return { x: event.clientX - edge.left, y: event.clientY - edge.top };
  };
  function down(event: PointerEvent<HTMLDivElement>) {
    if (event.button > 1) return;
    const here = spot(event);
    fingers.current.set(event.pointerId, here);
    press.current = { ...here, moved: fingers.current.size > 1 };
    event.currentTarget.setPointerCapture?.(event.pointerId);
  }
  function drag(event: PointerEvent<HTMLDivElement>) {
    const before = fingers.current.get(event.pointerId);
    if (!before || !press.current) return;
    const here = spot(event);
    if (!press.current.moved && Math.hypot(here.x - press.current.x, here.y - press.current.y) < 5) return;
    press.current.moved = true;
    const others = [...fingers.current].filter(([id]) => id !== event.pointerId);
    fingers.current.set(event.pointerId, here);
    const [dx, dy] = [here.x - before.x, here.y - before.y];
    const height = event.currentTarget.clientHeight || 1;
    if (others.length > 0) {
      const [, other] = others[0];
      const apart = (p: typeof here) => Math.max(1, Math.hypot(p.x - other.x, p.y - other.y));
      stage.current?.move({ zoom: apart(here) / apart(before), right: dx / 2 / height, up: -dy / 2 / height, held: true });
    } else if (event.shiftKey || event.buttons === 4) stage.current?.move({ right: dx / height, up: -dy / height, held: true });
    else stage.current?.move({ yaw: -dx * 0.007, pitch: dy * 0.005, held: true });
  }
  function release(event: PointerEvent<HTMLDivElement>) {
    if (!fingers.current.delete(event.pointerId) || fingers.current.size > 0) return;
    const { x, y, moved } = press.current!;
    if (moved || event.type !== 'pointerup') return;
    // Without the browser's mouse events a finger does not give the view the keyboard, see onTouchEnd.
    if (event.pointerType !== 'mouse') event.currentTarget.focus({ preventScroll: true });
    const hit = stage.current?.pick(x, y);
    if (!hit) return;
    const device = devices.find(({ token }) => token === hit.device);
    const body = [...equipment, ...pipes].find(({ key: of }) => of === hit.equipment);
    onSelect(body ? toEquipment(chosen, body) : device ? toDevice(chosen, device) : hit.room ? toRoom(chosen, hit.floor, hit.room) : toFloor(hit.floor));
  }
  function key(event: KeyboardEvent<HTMLDivElement>) {
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    const arrow = KEYS[event.key];
    const step = event.key === 'PageUp' ? 1 : event.key === 'PageDown' ? -1 : 0;
    if (arrow) stage.current?.move(event.shiftKey ? { right: -arrow[0] * 0.08, up: -arrow[1] * 0.08 } : { yaw: arrow[0] * TURN, pitch: arrow[1] * TILT });
    else if (step) { if (floors[top + step]) onSelect(toFloor(floors[top + step].key)); }
    else if (event.key === '+') stage.current?.move({ zoom: 1.4 });
    else if (event.key === '-') stage.current?.move({ zoom: 1 / 1.4 });
    else if (event.key === 'Home') stage.current?.reset();
    else if (event.key === 'Escape') onSelect(toFloor(chosen.floor));
    else return;
    event.preventDefault();
  }
  // React listens to the wheel without the right to stop the page from zooming.
  useEffect(() => {
    const element = canvas.current!;
    const wheel = (event: WheelEvent) => {
      if (!event.ctrlKey && !event.metaKey) return;
      event.preventDefault();
      stage.current?.move({ zoom: Math.exp(-event.deltaY * 0.004), held: true });
    };
    element.addEventListener('wheel', wheel, { passive: false });
    return () => element.removeEventListener('wheel', wheel);
  }, []);

  const button = (label: string, icon: ReactNode, by: Parameters<StackStage['move']>[0] | null) => (
    <IconButton label={label} size="md" onClick={() => (by ? stage.current?.move(by) : stage.current?.reset())}>{icon}</IconButton>
  );
  return (
    <div className="space-y-2">
      <div ref={root} data-testid="stack" data-kind={kind} className="relative isolate h-[min(70vh,42rem)] min-h-72 w-full max-sm:h-104 overflow-clip rounded-md border border-border">
        <div
          role="application"
          aria-label={t(kind === 'full' ? 'viewFull' : 'viewStack')}
          aria-describedby="stack-keys"
          tabIndex={0}
          onPointerDown={down}
          onPointerMove={drag}
          onPointerUp={release}
          onPointerCancel={release}
          // A finger's click comes after its pointerup, on whatever lies there by then: the choice moves the
          // picture, and a marker or a floor name that arrived under the finger would be chosen instead.
          onTouchEnd={(event) => event.preventDefault()}
          onKeyDown={key}
          className="absolute inset-0 cursor-grab touch-none select-none outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
        >
          <canvas ref={canvas} aria-hidden="true" className="size-full" />
        </div>
        {!ready && <LoadingState spinner className="pointer-events-none absolute inset-0" />}
        <div aria-hidden="true">
          {named.map(({ key: room, name }) => (
            <span key={room} data-room-name={room} className="pointer-events-none invisible absolute left-0 top-0 whitespace-nowrap text-xs font-medium text-foreground [text-shadow:0_0_3px_hsl(var(--card)),0_0_3px_hsl(var(--card))]">{name}</span>
          ))}
        </div>
        <div role="group" aria-label={t('floors')}>
          {[...floors].reverse().map(({ key: floor, name, short }) => (
            <ToggleButton
              key={floor}
              data-floor={floor}
              pressed={floor === chosen.floor && !chosen.room && !chosen.device && !chosen.equipment}
              aria-label={[name, troubled.has(floor) && t('floorAlarms', { count: troubled.get(floor)!.count })].filter(Boolean).join(', ')}
              onClick={() => onSelect(toFloor(floor))}
              className={cn('invisible absolute left-0 top-0 inline-flex h-7 max-w-40 items-center gap-1.5 rounded-md border border-input bg-card px-2 text-xs font-medium text-foreground focus-visible:ring-2 max-sm:min-h-7 max-sm:min-w-7',
                floor === chosen.floor && 'border-primary-fill bg-primary-fill text-primary-foreground')}
            >
              <span className="truncate max-sm:hidden">{name}</span><span className="sm:hidden">{short}</span>
              {troubled.has(floor) && <DeviceMark state={troubled.get(floor)!.worst} className="size-4.5 border text-[11px]" />}
            </ToggleButton>
          ))}
        </div>
        {tags.length > 0 && (
          <div role="group" aria-label={t('equipment')}>
            {tags.map((body) => {
              const pressed = body.key === chosen.equipment;
              return (
                <ToggleButton
                  key={body.key}
                  data-tag={body.key}
                  pressed={pressed}
                  aria-label={spokenEquipment(body, body.kind === 'pipe' ? pipeBetween(body, equipment, t) : roomNames.get(body.roomKey), t)}
                  onClick={() => onSelect(toEquipment(chosen, body))}
                  className={cn('invisible absolute left-0 top-0 inline-flex h-6.5 max-w-52 items-center gap-1.5 rounded-md border border-input bg-card px-1 pe-2 text-xs text-foreground focus-visible:ring-2 max-sm:min-h-6.5 max-sm:min-w-7', pressed && 'z-10 border-foreground outline-1 outline-foreground')}
                >
                  <EquipmentMark of={body} className="size-4.5 border text-[9px]" />
                  <span className="truncate"><span className="font-medium">{body.label}</span> <span className="text-muted-foreground max-sm:hidden">{equipmentText(body, t)}</span></span>
                </ToggleButton>
              );
            })}
          </div>
        )}
        <div role="group" aria-label={t('pins')}>
          {pins.map((device) => {
            const reading = loud.includes(device) ? shownReading(device) : undefined;
            const pressed = device.token === chosen.device;
            return (
              <ToggleButton
                key={device.token}
                data-pin={device.token}
                pressed={pressed}
                aria-label={spokenDevice(device, roomNames.get(device.room!), t)}
                onClick={() => onSelect(toDevice(chosen, device))}
                className={cn('group invisible absolute -left-3.5 -top-9 flex h-9 w-7 origin-bottom rounded-md focus-visible:z-30 focus-visible:ring-2 max-sm:min-h-9 max-sm:min-w-7 data-[covered]:opacity-45',
                  device.state === 'alarm' ? 'z-20' : device.state === 'warning' && 'z-10', pressed && 'z-30 data-[covered]:opacity-100')}
              >
                <Teardrop state={device.state} chosen={pressed} />
                {reading && (
                  <span aria-hidden className="pointer-events-none absolute left-7 top-0.5 max-w-36 truncate rounded-full border border-input bg-card px-2 py-0.5 text-xs font-medium tabular-nums text-foreground">{readingText(reading)}</span>
                )}
              </ToggleButton>
            );
          })}
        </div>
      </div>
      {unmarked > 0 && <p role="status" className="text-xs text-muted-foreground">{t('unmarked', { count: unmarked })}</p>}
      {kind === 'full' && <p className="text-xs text-muted-foreground">{t('schematic')}</p>}
      <div className="flex flex-wrap items-center gap-2">
        {button(t('turnLeft'), <RotateCw size={16} />, { yaw: -TURN })}
        {button(t('turnRight'), <RotateCcw size={16} />, { yaw: TURN })}
        {button(t('zoomIn'), <ZoomIn size={16} />, { zoom: 1.4 })}
        {button(t('zoomOut'), <ZoomOut size={16} />, { zoom: 1 / 1.4 })}
        {button(t('zoomBuilding'), <Maximize size={16} />, null)}
        <p id="stack-keys" className="basis-full text-xs text-muted-foreground">{t('keysStack')}</p>
      </div>
    </div>
  );
}

/** Filled for an alarm, an outline for a warning, a dot for a device that reports, dashed for one that is silent. The tip is where it stands. */
const DROP: Record<DeviceState, { sign: string; body: string; ink: string }> = {
  alarm: { sign: '!', body: 'fill-destructive-fill stroke-card', ink: 'fill-destructive-foreground' },
  warning: { sign: '!', body: 'fill-card stroke-warning-fill', ink: 'fill-warning' },
  reporting: { sign: '', body: 'fill-primary-fill stroke-card', ink: 'fill-primary-foreground' },
  silent: { sign: '?', body: 'fill-card stroke-muted-foreground [stroke-dasharray:3_2]', ink: 'fill-foreground' },
};

function Teardrop({ state, chosen }: { state: DeviceState; chosen: boolean }) {
  const { sign, body, ink } = DROP[state];
  return (
    <svg aria-hidden viewBox="0 0 28 36" data-state-mark={state} className={cn('size-full origin-bottom overflow-visible', state === 'alarm' && 'scale-115', state === 'reporting' && !chosen && 'scale-80')}>
      {chosen && <path d={PATH} className="fill-none stroke-foreground" strokeWidth={7} />}
      <path d={PATH} className={body} strokeWidth={state === 'warning' ? 3 : 2} />
      {sign ? <text x={14} y={18.5} textAnchor="middle" className={cn('text-[15px] font-bold', ink)}>{sign}</text> : <circle cx={14} cy={13} r={4} className={ink} />}
    </svg>
  );
}
const PATH = 'M14 35C14 35 3 21.5 3 13a11 11 0 1 1 22 0C25 21.5 14 35 14 35Z';
