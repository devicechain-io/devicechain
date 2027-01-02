// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The floor as a drawing: rooms, the picture they were traced from, a scale bar, the equipment that stands
// there and a pin for every device, as far as the caller may see where they are. The list beside it says the same as text.
import { useMemo, type MouseEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useElementSize } from '@devicechain/widget-sdk';
import { ToggleButton } from '@/components/ui/toggle-button';
import type { BuildingRoom, FloorPicture } from '@/lib/api/buildings';
import { recordName } from '@/lib/record-name';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/buildings';
import { placeLabel, type LabelRect } from '../../../../../packages/widgets/src/image-layout';
import { DeviceMark } from './DeviceMark';
import type { SeenDevice } from './reported';
import { ReportedAccuracy, ReportedMark } from './ReportedMark';
import { equipmentAt, footprint, isDrawable, pipeAt } from './equipment';
import type { FloorSelection } from './floor-selection';
import { hasRoute, pipeBetween, pipePath, spokenEquipment, type LiveEquipment, type LivePiece, type LivePipe } from './live-equipment';
import { EquipmentSymbol, Footprint, PipeRun } from './PlanEquipment';
import { boundsOf, covers, hasPlace, labelWidth, placeSigns, placeSymbols, tagTexts, weight } from './plan-symbols';
import { Picture, Room, RoomName, ScaleBar, nameRect } from './PlanParts';
import { readingText, shownReading, spokenDevice, type PlanDevice } from './plan-device';
import { NO_PICTURE, areaOf, fitted, fromScreen, toMetres, toPixels, toScreen, type Backdrop, type Point } from './transform';

const UNMEASURED = { width: 720, height: 480 };
const MARK = 15;
/** How far beside a pipe or a small piece of equipment a finger still means it, in screen pixels. */
const REACH = 12;
/** This near to a pipe it is the pipe that is meant, not what stands beside it. */
const ON_PIPE = 2;
const NONE: readonly never[] = [];

interface PlanViewProps {
  rooms: Pick<BuildingRoom, 'key' | 'name' | 'polygon'>[];
  /** What is drawn, when a heading beside it already says so. The rooms carry no names then. */
  label?: string;
  /** Those of this floor. */
  devices: PlanDevice[];
  /** Those that report a position on this floor. */
  reported?: readonly SeenDevice[];
  /** That of this floor. What has no place is not drawn. */
  equipment?: readonly LiveEquipment[];
  pipes?: readonly LivePipe[];
  /** The picture to draw, once it is there and wanted. */
  picture: (FloorPicture & { url: string }) | null;
  /** How the picture lies on the plan, also while it is not drawn. */
  backdrop: Backdrop | null | undefined;
  chosen: FloorSelection;
  onRoom: (room: string) => void;
  onDevice: (device: PlanDevice) => void;
  /** A pipe too. */
  onEquipment?: (piece: LivePiece) => void;
}

export function PlanView({ rooms, label: heading, devices, reported = NONE, equipment = NONE, pipes = NONE, picture, backdrop, chosen, onRoom, onDevice, onEquipment }: PlanViewProps) {
  const { t } = useTranslation('buildings');
  const [stage, measured] = useElementSize<HTMLDivElement>();
  const box = measured.width > 0 && measured.height > 0 ? measured : UNMEASURED;
  const lie = backdrop ?? NO_PICTURE;
  const outlines = useMemo(() => rooms.map((room) => ({ room, corners: room.polygon.map(({ x, y }) => toPixels(lie, [x, y])) })), [rooms, lie]);
  const area = useMemo(() => areaOf(outlines.flatMap(({ corners }) => corners)), [outlines]);
  const drawing = { width: box.width, height: box.height - 32 };
  const view = fitted(area, drawing);

  const drawn = outlines.map(({ room, corners }) => {
    const points = corners.map((corner) => toScreen(view, corner));
    return { room, points, name: heading === undefined ? nameRect(room.name, points) : undefined };
  });
  const order = new Map(rooms.map((room, i) => [room.key, i]));
  const names = new Map(rooms.map((room) => [room.key, room.name]));
  const pins = devices.flatMap((device) => {
    if (!device.point || device.room === null) return [];
    const [left, top] = toScreen(view, toPixels(lie, [device.point.x, device.point.y]));
    return [{ device, left, top }];
  }).sort((a, b) => order.get(a.device.room!)! - order.get(b.device.room!)!);
  const seen = reported.map((device) => {
    const [left, top] = toScreen(view, toPixels(lie, [device.point.x, device.point.y]));
    return { device, left, top };
  });
  const marks = [...pins, ...seen].map(({ left, top }) => ({ left: left - MARK, top: top - MARK, width: 2 * MARK, height: 2 * MARK }));
  const taken: LabelRect[] = [
    ...marks,
    ...drawn.flatMap(({ name }) => name ?? []),
  ];

  const pixelsPerMetre = view.scale / lie.metresPerPixel;
  const onScreen = (point: Point) => toScreen(view, toPixels(lie, point));
  const bodies = equipment.filter(hasPlace).filter(isDrawable).map((body) => {
    const { ring, front } = footprint(body);
    return { body, room: drawn.find(({ room }) => room.key === body.roomKey)?.points ?? [], ring: ring.map(onScreen), front: onScreen(front), middle: onScreen([body.base[0], body.base[1]]), side: Math.min(body.size[0], body.size[1]) * pixelsPerMetre };
  });
  const symbols = placeSymbols(bodies, marks, taken, drawing, chosen.equipment);
  const outlinesOf = bodies.map(({ body, ring }) => ({ key: `body ${body.key}`, rect: boundsOf(ring) }));
  const runs = pipes.filter(hasRoute).flatMap((pipe) => {
    const way = pipePath(pipe, equipment);
    return way ? [{ pipe, way: way.map(([x, y]) => onScreen([x, y])), width: Math.max(3, pipe.diameter * pixelsPerMetre) }] : [];
  });
  const signs = placeSigns(runs, outlinesOf.map(({ rect }) => rect), taken, drawing, chosen.equipment);

  // One text each where there is room, what matters first.
  const labels = new Map<string, { text: string; kept: string; rect: LabelRect }>();
  // `kept`: the end of the text that stays readable when the rest is cut.
  const wanted: { of: string; texts: string[]; kept?: string; left: number; top: number; radius: number; weight: number }[] = [
    ...pins.flatMap(({ device, left, top }) => {
      const reading = shownReading(device);
      // The value first: a long name is what gets cut.
      return reading ? [{ of: `pin ${device.token}`, texts: [`${readingText(reading)} ${reading.name}`], left, top, radius: MARK, weight: device.token === chosen.device ? 0 : device.alarms.length > 0 ? 1 : 2 }] : [];
    }),
    ...bodies.flatMap(({ body }) => {
      const spot = symbols.get(body.key);
      return spot ? [{ of: `body ${body.key}`, texts: tagTexts(body), left: spot.left, top: spot.top, radius: spot.size / 2, weight: weight(body, chosen.equipment) }] : [];
    }),
    ...runs.flatMap(({ pipe }) => {
      const spot = signs.get(pipe.key);
      return spot ? [{ of: `pipe ${pipe.key}`, texts: tagTexts(pipe), left: spot.left, top: spot.top, radius: spot.size / 2, weight: weight(pipe, chosen.equipment) }] : [];
    }),
    ...seen.map(({ device, left, top }) => {
      const age = device.old ? t('reportedOldShort', { age: device.age }) : device.age;
      return { of: `seen ${device.token}`, texts: [`${recordName(device)} · ${age}`, age], kept: ` · ${age}`, left, top, radius: MARK, weight: 1 };
    }),
  ].sort((a, b) => a.weight - b.weight);
  for (const { of, texts, kept, left, top, radius } of wanted) {
    const others = [...taken, ...outlinesOf.flatMap(({ key, rect }) => (key === of ? [] : rect))];
    for (const text of texts) {
      const rect = placeLabel(left, top, drawing, others, radius, 1, { width: labelWidth(text) });
      if (!rect) continue;
      taken.push(rect);
      labels.set(of, { text, kept: kept && text.endsWith(kept) ? kept : '', rect });
      break;
    }
  }

  function onPress(event: MouseEvent<SVGElement>, room?: string) {
    const edge = event.currentTarget.ownerSVGElement?.getBoundingClientRect();
    const [x, y] = [event.clientX - (edge?.left ?? 0), event.clientY - (edge?.top ?? 0)];
    const point = toMetres(lie, fromScreen(view, [x, y]));
    const all = bodies.map(({ body }) => body);
    // A small sign lets the click through to here. What it stands for goes before what is under it.
    const signed = all.find(({ key }) => covers(symbols.get(key), x, y)) ?? runs.find(({ pipe: { key } }) => covers(signs.get(key), x, y))?.pipe;
    const pipeBy = (reach: number) => pipeAt(runs.map(({ pipe }) => pipe), all, point, reach / pixelsPerMetre);
    const piece = onEquipment && (signed ?? equipmentAt(all, point, 0) ?? pipeBy(ON_PIPE) ?? equipmentAt(all, point, REACH / pixelsPerMetre) ?? pipeBy(REACH));
    if (piece) onEquipment(piece);
    else if (room) onRoom(room);
  }

  return (
    <div ref={stage} data-testid="plan" className="relative max-h-[min(70vh,42rem)] min-h-60 w-full overflow-clip" style={{ aspectRatio: area.width / area.height }}>
      <svg aria-hidden="true" width={box.width} height={box.height} className="absolute inset-0">
        {picture && <Picture picture={picture} view={view} />}
        {drawn.map(({ room, points }) => (
          <Room key={room.key} room={room.name} corners={points} name={undefined} over={picture !== null}
            chosen={chosen.room === room.key} alarm={devices.some((d) => d.room === room.key && d.state === 'alarm')}
            onChoose={(event) => onPress(event, room.key)} />
        ))}
        {seen.map(({ device, left, top }) => (
          <ReportedAccuracy key={`accuracy ${device.token}`} device={device} left={left} top={top} pixelsPerMetre={pixelsPerMetre} />
        ))}
        {runs.map((run) => <PipeRun key={run.pipe.key} {...run} sign={signs.get(run.pipe.key)} chosen={run.pipe.key === chosen.equipment} reach={REACH} onPress={onEquipment && onPress} />)}
        {bodies.map((one) => <Footprint key={one.body.key} {...one} spot={symbols.get(one.body.key)} chosen={one.body.key === chosen.equipment} />)}
        {drawn.map(({ room, name }) => name && <RoomName key={room.key} room={room.name} at={name} />)}
        <ScaleBar left={view.left + 4} top={box.height - 10} pixelsPerMetre={pixelsPerMetre} room={box.width * 0.3} />
      </svg>
      <div aria-hidden>
        {[...labels].map(([of, { text, kept, rect }]) => (
          <span key={of} data-label={of} className="pointer-events-none absolute flex items-center justify-center" style={rect}>
            <span className={cn('flex max-w-full whitespace-pre border border-input bg-card px-2 py-0.5 text-xs font-medium tabular-nums text-foreground', of.startsWith('pin') ? 'rounded-full' : 'rounded-[3px]', of.startsWith('seen') && 'border-dashed border-primary')}>
              <span className="min-w-0 truncate">{text.slice(0, text.length - kept.length)}</span>
              {kept && <span data-kept className="shrink-0">{kept}</span>}
            </span>
          </span>
        ))}
      </div>
      {bodies.length > 0 && (
        <div role="group" aria-label={t('equipment')}>
          {bodies.map(({ body, middle }) => (
            <EquipmentSymbol key={body.key} body={body} spot={symbols.get(body.key)} middle={middle} chosen={body.key === chosen.equipment}
              label={spokenEquipment(body, names.get(body.roomKey), t)} onChoose={() => onEquipment?.(body)} />
          ))}
        </div>
      )}
      {runs.length > 0 && (
        <div role="group" aria-label={t('pipes')}>
          {runs.map(({ pipe, way }) => (
            <EquipmentSymbol key={pipe.key} body={pipe} spot={signs.get(pipe.key)} middle={way[0]} chosen={pipe.key === chosen.equipment}
              label={spokenEquipment(pipe, pipeBetween(pipe, equipment, t), t)} onChoose={() => onEquipment?.(pipe)} />
          ))}
        </div>
      )}
      {seen.length > 0 && (
        <div role="group" aria-label={t('reportedPins')}>
          {seen.map(({ device, left, top }) => (
            <span key={device.token} role="img" data-reported={device.token} className="pointer-events-none absolute flex -translate-x-1/2 -translate-y-1/2" style={{ left, top }}
              aria-label={t(device.old ? 'reportedSpokenOld' : 'reportedSpoken', { number: device.number, name: recordName(device), room: names.get(device.room), age: device.age })}>
              <ReportedMark number={device.number} old={device.old} />
            </span>
          ))}
        </div>
      )}
      <div role="group" aria-label={heading ?? t('pins')}>
        {pins.map(({ device, left, top }) => (
          <ToggleButton
            key={device.token}
            pressed={chosen.device === device.token}
            aria-label={spokenDevice(device, names.get(device.room!), t)}
            data-pin={device.token}
            onClick={() => onDevice(device)}
            className={cn('absolute flex size-6 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full focus-visible:ring-2 focus-visible:ring-offset-2 max-sm:min-h-6 max-sm:min-w-6',
              chosen.device === device.token && 'z-10 outline-2 outline-offset-2 outline-ring')}
            style={{ left, top }}
          >
            <DeviceMark state={device.state} />
          </ToggleButton>
        ))}
      </div>
    </div>
  );
}
