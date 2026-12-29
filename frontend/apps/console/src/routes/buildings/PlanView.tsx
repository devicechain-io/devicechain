// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The floor as a drawing: rooms, the picture they were traced from, a scale bar and a pin for every
// device whose position the caller may see. The list beside it says the same as text.
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { useElementSize } from '@devicechain/widget-sdk';
import { ToggleButton } from '@/components/ui/toggle-button';
import type { BuildingRoom, FloorPicture } from '@/lib/api/buildings';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/buildings';
import { placeLabel, type LabelRect } from '../../../../../packages/widgets/src/image-layout';
import { DeviceMark } from './DeviceMark';
import { firstReading, metresText, readingText, spokenDevice, type PlanDevice, type Selection } from './plan-device';
import { NO_PICTURE, areaOf, fitted, scaleBar, toPixels, toScreen, type Backdrop, type Point, type View } from './transform';

const UNMEASURED = { width: 720, height: 480 };
const MARK = 15;

interface PlanViewProps {
  rooms: BuildingRoom[];
  devices: PlanDevice[];
  /** The picture to draw, once it is there and wanted. */
  picture: (FloorPicture & { url: string }) | null;
  /** How the picture lies on the plan, also while it is not drawn. */
  backdrop: Backdrop | null | undefined;
  chosen: Selection;
  onChoose: (selection: Selection) => void;
}

export function PlanView({ rooms, devices, picture, backdrop, chosen, onChoose }: PlanViewProps) {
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
    return { room, points, name: nameRect(room.name, points) };
  });
  const order = new Map(rooms.map((room, i) => [room.key, i]));
  const names = new Map(rooms.map((room) => [room.key, room.name]));
  const pins = devices.flatMap((device) => {
    if (!device.point || device.room === null) return [];
    const [left, top] = toScreen(view, toPixels(lie, [device.point.x, device.point.y]));
    return [{ device, left, top }];
  }).sort((a, b) => order.get(a.device.room!)! - order.get(b.device.room!)!);
  const taken: LabelRect[] = [
    ...pins.map(({ left, top }) => ({ left: left - MARK, top: top - MARK, width: 2 * MARK, height: 2 * MARK })),
    ...drawn.flatMap(({ name }) => name ?? []),
  ];
  const bar = scaleBar(view.scale / lie.metresPerPixel, box.width * 0.3);

  return (
    <div ref={stage} data-testid="plan" className="relative max-h-[min(70vh,42rem)] min-h-60 w-full overflow-clip" style={{ aspectRatio: area.width / area.height }}>
      <svg aria-hidden="true" width={box.width} height={box.height} className="absolute inset-0">
        {picture && <Picture picture={picture} view={view} />}
        {drawn.map(({ room, points, name }) => (
          <Room key={room.key} room={room} corners={points} name={name} over={picture !== null}
            chosen={chosen.room === room.key} alarm={devices.some((d) => d.room === room.key && d.state === 'alarm')}
            onChoose={() => onChoose(chosen.room === room.key && !chosen.device ? {} : { room: room.key })} />
        ))}
        <g transform={`translate(${view.left + 4} ${box.height - 10})`} className="text-muted-foreground">
          <path d={`M.5 -6v6h${bar.width}v-6`} fill="none" stroke="currentColor" />
          <text x={bar.width + 8} className="fill-current text-xs" data-testid="scale">
            {metresText(bar.metres)}
          </text>
        </g>
      </svg>
      <div role="group" aria-label={t('pins')}>
        {pins.map(({ device, left, top }) => {
          const reading = firstReading(device);
          const width = reading ? Math.min(96, 20 + 7.5 * readingText(reading).length) : 0;
          const label = reading && placeLabel(left, top, drawing, taken, MARK, 1, { width });
          if (label) taken.push(label);
          return (
            <span key={device.token}>
              {label && (
                <span aria-hidden className="pointer-events-none absolute flex items-center justify-center" style={label}>
                  <span className="max-w-full truncate rounded-full border border-input bg-card px-2 py-0.5 text-xs font-medium tabular-nums text-foreground">{readingText(reading)}</span>
                </span>
              )}
              <ToggleButton
                pressed={chosen.device === device.token}
                aria-label={spokenDevice(device, names.get(device.room!), t)}
                data-pin={device.token}
                onClick={() => onChoose(chosen.device === device.token ? {} : { room: device.room!, device: device.token })}
                className={cn('absolute flex size-6 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full focus-visible:ring-2 focus-visible:ring-offset-2 max-sm:min-h-6 max-sm:min-w-6',
                  chosen.device === device.token && 'z-10 outline-2 outline-offset-2 outline-ring')}
                style={{ left, top }}
              >
                <DeviceMark state={device.state} />
              </ToggleButton>
            </span>
          );
        })}
      </div>
    </div>
  );
}

function Picture({ picture, view }: { picture: FloorPicture & { url: string }; view: View }) {
  const [x, y] = toScreen(view, [0, 0]);
  return <image href={picture.url} x={x} y={y} width={picture.widthPx * view.scale} height={picture.heightPx * view.scale} preserveAspectRatio="none" className="dark:opacity-60" />;
}

/** Where a room's name goes, in its top left corner. None when it is wider than the room. */
function nameRect(name: string, corners: Point[]): LabelRect | undefined {
  const left = Math.min(...corners.map(([x]) => x)) + 8;
  const width = name.length * 7;
  if (left + width + 2 > Math.max(...corners.map(([x]) => x))) return undefined;
  return { left, top: Math.min(...corners.map(([, y]) => y)) + 6, width, height: 15 };
}

function Room({ room, corners, name, over, chosen, alarm, onChoose }: { room: BuildingRoom; corners: Point[]; name: LabelRect | undefined; over: boolean; chosen: boolean; alarm: boolean; onChoose: () => void }) {
  return (
    <g>
      <polygon
        points={corners.map((corner) => corner.join(',')).join(' ')}
        onClick={onChoose}
        data-room={room.name}
        className={cn('cursor-pointer stroke-muted-foreground stroke-2',
          alarm ? 'fill-destructive/15' : chosen ? 'fill-primary/20' : over ? 'fill-primary/5' : 'fill-muted', chosen && 'stroke-primary stroke-3')}
      />
      {name && (
        <text x={name.left} y={name.top + 12} className="pointer-events-none fill-foreground stroke-card text-xs font-medium [paint-order:stroke]" strokeWidth={4}>{room.name}</text>
      )}
    </g>
  );
}
