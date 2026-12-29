// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the plan and its editor draw the same way.
import { cn } from '@/lib/utils';
import type { LabelRect } from '../../../../../packages/widgets/src/image-layout';
import { metresText } from './plan-device';
import { scaleBar, toScreen, type Point, type View } from './transform';

export interface ShownFloorPicture {
  url: string;
  widthPx: number;
  heightPx: number;
}

export function Picture({ picture, view }: { picture: ShownFloorPicture; view: View }) {
  const [x, y] = toScreen(view, [0, 0]);
  return <image href={picture.url} x={x} y={y} width={picture.widthPx * view.scale} height={picture.heightPx * view.scale} preserveAspectRatio="none" className="dark:opacity-60" />;
}

/** Where a room's name goes, in its top left corner. None when it is wider than the room. */
export function nameRect(name: string, corners: Point[]): LabelRect | undefined {
  const left = Math.min(...corners.map(([x]) => x)) + 8;
  const width = name.length * 7;
  if (left + width + 2 > Math.max(...corners.map(([x]) => x))) return undefined;
  return { left, top: Math.min(...corners.map(([, y]) => y)) + 6, width, height: 15 };
}

export function Room({ room, corners, name, over, chosen, alarm, onChoose }: { room: string; corners: Point[]; name: LabelRect | undefined; over: boolean; chosen: boolean; alarm: boolean; onChoose?: () => void }) {
  return (
    <g>
      <polygon
        points={corners.map((corner) => corner.join(',')).join(' ')}
        onClick={onChoose}
        data-room={room}
        className={cn(onChoose && 'cursor-pointer', 'stroke-muted-foreground stroke-2',
          alarm ? 'fill-destructive/15' : chosen ? 'fill-primary/20' : over ? 'fill-primary/5' : 'fill-muted', chosen && 'stroke-primary stroke-3')}
      />
      {name && (
        <text x={name.left} y={name.top + 12} className="pointer-events-none fill-foreground stroke-card text-xs font-medium [paint-order:stroke]" strokeWidth={4}>{room}</text>
      )}
    </g>
  );
}

export function ScaleBar({ left, top, pixelsPerMetre, room }: { left: number; top: number; pixelsPerMetre: number; room: number }) {
  const bar = scaleBar(pixelsPerMetre, room);
  return (
    <g transform={`translate(${left} ${top})`} className="text-muted-foreground">
      <path d={`M.5 -6v6h${bar.width}v-6`} fill="none" stroke="currentColor" />
      <text x={bar.width + 8} className="fill-current text-xs" data-testid="scale">{metresText(bar.metres)}</text>
    </g>
  );
}
