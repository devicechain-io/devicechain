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
import type { FloorSelection } from './floor-selection';
import { Picture, Room, ScaleBar, nameRect } from './PlanParts';
import { readingText, shownReading, spokenDevice, type PlanDevice } from './plan-device';
import { NO_PICTURE, areaOf, fitted, toPixels, toScreen, type Backdrop } from './transform';

const UNMEASURED = { width: 720, height: 480 };
const MARK = 15;

interface PlanViewProps {
  rooms: Pick<BuildingRoom, 'key' | 'name' | 'polygon'>[];
  /** What is drawn, when a heading beside it already says so. The rooms carry no names then. */
  label?: string;
  /** Those of this floor. */
  devices: PlanDevice[];
  /** The picture to draw, once it is there and wanted. */
  picture: (FloorPicture & { url: string }) | null;
  /** How the picture lies on the plan, also while it is not drawn. */
  backdrop: Backdrop | null | undefined;
  chosen: FloorSelection;
  onRoom: (room: string) => void;
  onDevice: (device: PlanDevice) => void;
}

export function PlanView({ rooms, label: heading, devices, picture, backdrop, chosen, onRoom, onDevice }: PlanViewProps) {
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
  const taken: LabelRect[] = [
    ...pins.map(({ left, top }) => ({ left: left - MARK, top: top - MARK, width: 2 * MARK, height: 2 * MARK })),
    ...drawn.flatMap(({ name }) => name ?? []),
  ];

  return (
    <div ref={stage} data-testid="plan" className="relative max-h-[min(70vh,42rem)] min-h-60 w-full overflow-clip" style={{ aspectRatio: area.width / area.height }}>
      <svg aria-hidden="true" width={box.width} height={box.height} className="absolute inset-0">
        {picture && <Picture picture={picture} view={view} />}
        {drawn.map(({ room, points, name }) => (
          <Room key={room.key} room={room.name} corners={points} name={name} over={picture !== null}
            chosen={chosen.room === room.key} alarm={devices.some((d) => d.room === room.key && d.state === 'alarm')}
            onChoose={() => onRoom(room.key)} />
        ))}
        <ScaleBar left={view.left + 4} top={box.height - 10} pixelsPerMetre={view.scale / lie.metresPerPixel} room={box.width * 0.3} />
      </svg>
      <div role="group" aria-label={heading ?? t('pins')}>
        {pins.map(({ device, left, top }) => {
          const reading = shownReading(device);
          // The value first: a long name is what gets cut.
          const text = reading && `${readingText(reading)} ${reading.name}`;
          const width = text ? Math.min(168, 20 + 7.5 * text.length) : 0;
          const label = text && placeLabel(left, top, drawing, taken, MARK, 1, { width });
          if (label) taken.push(label);
          return (
            <span key={device.token}>
              {label && (
                <span aria-hidden className="pointer-events-none absolute flex items-center justify-center" style={label}>
                  <span className="max-w-full truncate rounded-full border border-input bg-card px-2 py-0.5 text-xs font-medium tabular-nums text-foreground">{text}</span>
                </span>
              )}
              <ToggleButton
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
            </span>
          );
        })}
      </div>
    </div>
  );
}
