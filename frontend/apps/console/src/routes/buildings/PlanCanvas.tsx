// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The picture of the floor to draw on. A click and the drawing cursor do the same: Tab to the
// drawing, arrows move the cursor (with Shift further), Enter sets a point, Backspace takes the last
// one back, Escape stops. Every place leaves here in the plan's own measure, never in screen pixels.
import { useState, type KeyboardEvent, type PointerEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Maximize, ZoomIn, ZoomOut } from 'lucide-react';
import { useElementSize } from '@devicechain/widget-sdk';
import { IconButton } from '@/components/ui/icon-button';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/buildings';
import { Picture, Room, ScaleBar, nameRect, type ShownFloorPicture } from './PlanParts';
import { placeText } from './plan-device';
import { holds, snapped, type Ring } from './rings';
import { fromScreen, scaleBar, toMetres, toPixels, toScreen, zoomed, type Backdrop, type Point, type Zoom } from './transform';

const UNMEASURED = { width: 720, height: 480 };
const REACH = 8;
const MOST = 40;
const ARROWS: Record<string, Point> = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };

export interface PlanCanvasProps {
  label: string;
  picture: ShownFloorPicture;
  lie: Backdrop;
  /** False while there is no scale yet: places are then picture pixels. */
  metric?: boolean;
  rooms: { key: string; name: string; polygon: Ring }[];
  chosen?: string;
  onChoose?: (room: string | undefined) => void;
  /** The corners set so far while a room is drawn. */
  drawing?: Ring;
  marks?: { key: string; label: string; point: Point; chosen?: boolean }[];
  /** With it a click or Enter sets a point; without it they choose a room. */
  onPoint?: (point: Point) => void;
  onUndo?: () => void;
  onCancel?: () => void;
  /** With it the corners of the chosen room can be dragged. */
  onMoveCorner?: (index: number, point: Point) => void;
}

export function PlanCanvas({ label, picture, lie, metric = true, rooms, chosen, onChoose, drawing, marks = [], onPoint, onUndo, onCancel, onMoveCorner }: PlanCanvasProps) {
  const { t } = useTranslation('buildings');
  const [stage, measured] = useElementSize<HTMLDivElement>();
  const box = measured.width > 0 && measured.height > 0 ? measured : UNMEASURED;
  const area = { left: 0, top: 0, width: picture.widthPx, height: picture.heightPx };
  const whole: Zoom = { times: 1, centre: [picture.widthPx / 2, picture.heightPx / 2] };
  const [zoom, setZoom] = useState(whole);
  const [cursor, setCursor] = useState<Point>();
  const [typing, setTyping] = useState(false);
  const [spoken, setSpoken] = useState('');
  const [grip, setGrip] = useState<{ from: Point; centre: Point; corner?: number; moved: boolean }>();
  const view = zoomed(area, box, zoom);
  const perMetre = view.scale / lie.metresPerPixel;

  const inside = ([x, y]: Point): Point => [Math.max(0, Math.min(picture.widthPx, x)), Math.max(0, Math.min(picture.heightPx, y))];
  const onScreen = (point: Point) => toScreen(view, toPixels(lie, point));
  const edited = rooms.find((room) => room.key === chosen);
  // The keyboard places finer than the hand: it reaches less far than one of its steps.
  const step = scaleBar(perMetre, 14).metres;
  const meant = (point: Point, corner?: number, reach = REACH / perMetre): Point => {
    const ring = corner === undefined ? undefined : edited?.polygon;
    const beside = ring ? [ring[(corner! + 1) % ring.length], ring[(corner! + ring.length - 1) % ring.length]]
      : drawing?.length ? [drawing[0], drawing[drawing.length - 1]] : [];
    return snapped(point, rooms.filter((room) => !ring || room !== edited).map((room) => room.polygon), beside, reach);
  };
  const under = (event: PointerEvent): Point => {
    const edge = event.currentTarget.getBoundingClientRect();
    return [event.clientX - edge.left, event.clientY - edge.top];
  };
  const act = (point: Point, reach?: number) => {
    if (onPoint) onPoint(meant(point, undefined, reach));
    else onChoose?.(rooms.find((room) => holds(room.polygon, point))?.key);
  };
  const zoomBy = (factor: number) => setZoom(({ times, centre }) => ({ times: Math.max(1, Math.min(MOST, times * factor)), centre }));

  function press(event: PointerEvent<HTMLDivElement>) {
    if (event.button !== 0) return;
    const corner = (event.target as Element).getAttribute('data-corner');
    setGrip({ from: under(event), centre: zoom.centre, corner: corner === null ? undefined : Number(corner), moved: false });
    event.currentTarget.setPointerCapture?.(event.pointerId);
  }
  function drag(event: PointerEvent<HTMLDivElement>) {
    const at = under(event);
    const point = toMetres(lie, inside(fromScreen(view, at)));
    setCursor(point);
    setTyping(false);
    if (!grip || (!grip.moved && Math.hypot(at[0] - grip.from[0], at[1] - grip.from[1]) < 4)) return;
    if (!grip.moved) setGrip({ ...grip, moved: true });
    if (grip.corner !== undefined) onMoveCorner?.(grip.corner, meant(point, grip.corner));
    else setZoom({ ...zoom, centre: inside([grip.centre[0] - (at[0] - grip.from[0]) / view.scale, grip.centre[1] - (at[1] - grip.from[1]) / view.scale]) });
  }
  function release(event: PointerEvent<HTMLDivElement>) {
    if (grip && !grip.moved && grip.corner === undefined) act(toMetres(lie, inside(fromScreen(view, under(event)))));
    setGrip(undefined);
  }
  function key(event: KeyboardEvent<HTMLDivElement>) {
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    const here = cursor ?? toMetres(lie, zoom.centre);
    const arrow = ARROWS[event.key];
    if (arrow || event.key === 'Enter') setTyping(true);
    if (arrow) {
      const far = (step * (event.shiftKey ? 10 : 1)) / lie.metresPerPixel;
      const [x, y] = toPixels(lie, here);
      const pixel = inside([x + arrow[0] * far, y + arrow[1] * far]);
      const next = toMetres(lie, pixel);
      const [left, top] = toScreen(view, pixel);
      if (left < 0 || top < 0 || left > box.width || top > box.height) setZoom({ ...zoom, centre: pixel });
      setCursor(next);
      setSpoken(placeText(next, metric, t));
    } else if (event.key === 'Enter' || event.key === ' ') {
      setCursor(here);
      act(here, step / 2);
    } else if (event.key === '+') zoomBy(1.5);
    else if (event.key === '-') zoomBy(1 / 1.5);
    else if (event.key === 'Backspace' && onUndo) onUndo();
    else if (event.key === 'Escape' && onCancel) onCancel();
    else return;
    event.preventDefault();
  }

  const at = cursor && onScreen(onPoint ? meant(cursor, undefined, typing ? step / 2 : undefined) : cursor);
  const open = drawing?.map(onScreen) ?? [];
  const line = [...open, ...(at ? [at] : [])];
  return (
    <div className="space-y-2">
      <div
        ref={stage}
        role="application"
        aria-label={label}
        aria-describedby="plan-keys"
        tabIndex={0}
        data-testid="canvas"
        onPointerDown={press}
        onPointerMove={drag}
        onPointerUp={release}
        onPointerCancel={() => setGrip(undefined)}
        onKeyDown={key}
        className={cn('relative max-h-[min(70vh,42rem)] min-h-60 w-full touch-none select-none overflow-clip rounded-md border border-border outline-none focus-visible:ring-2 focus-visible:ring-ring',
          onPoint ? 'cursor-crosshair' : 'cursor-grab')}
        style={{ aspectRatio: picture.widthPx / picture.heightPx }}
      >
        <svg aria-hidden="true" width={box.width} height={box.height} className="absolute inset-0">
          <Picture picture={picture} view={view} />
          {rooms.map((room) => {
            const corners = room.polygon.map(onScreen);
            return corners.length > 0 && <Room key={room.key} room={room.name} corners={corners} name={nameRect(room.name, corners)} over chosen={room.key === chosen} alarm={false} />;
          })}
          {open.length > 0 && <polyline points={line.map((p) => p.join(',')).join(' ')} className="fill-none stroke-primary stroke-3" />}
          {open.map(([x, y], i) => <circle key={i} cx={x} cy={y} r={i === 0 ? 7 : 5} className="fill-card stroke-primary stroke-2" />)}
          {onMoveCorner && edited?.polygon.map(onScreen).map(([x, y], i) => <circle key={i} data-corner={i} cx={x} cy={y} r={7} className="cursor-move fill-card stroke-primary stroke-2" />)}
          {marks.map((mark) => {
            const [x, y] = onScreen(mark.point);
            return (
              <g key={mark.key} data-mark={mark.key}>
                <circle cx={x} cy={y} r={mark.chosen ? 9 : 7} className="fill-primary-fill stroke-card stroke-2" />
                <text x={x + 12} y={y + 4} className="fill-foreground stroke-card text-xs font-medium [paint-order:stroke]" strokeWidth={4}>{mark.label}</text>
              </g>
            );
          })}
          {at && onPoint && <path d={`M${at[0] - 12} ${at[1]}h24M${at[0]} ${at[1] - 12}v24`} className="stroke-foreground stroke-2" data-testid="cursor" />}
          {metric && <ScaleBar left={10} top={box.height - 10} pixelsPerMetre={perMetre} room={box.width * 0.3} />}
        </svg>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <IconButton label={t('zoomIn')} size="md" onClick={() => zoomBy(1.5)}><ZoomIn size={16} /></IconButton>
        <IconButton label={t('zoomOut')} size="md" onClick={() => zoomBy(1 / 1.5)}><ZoomOut size={16} /></IconButton>
        <IconButton label={t('zoomAll')} size="md" onClick={() => setZoom(whole)}><Maximize size={16} /></IconButton>
        <span aria-hidden className="text-xs tabular-nums text-muted-foreground">{cursor && placeText(cursor, metric, t)}</span>
        <span aria-live="polite" className="sr-only">{spoken}</span>
        <p id="plan-keys" className="basis-full text-xs text-muted-foreground">{t(onPoint ? 'keysDraw' : 'keysLook')}</p>
      </div>
    </div>
  );
}
