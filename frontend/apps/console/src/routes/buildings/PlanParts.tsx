// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the plan and its editor draw the same way.
import { cn } from '@/lib/utils';
import type { LabelRect } from '../../../../../packages/widgets/src/image-layout';
import { metresText } from './plan-device';
import { scaleBar, toScreen, type Point, type View } from './transform';

export interface ShownFloorPicture {
  /** Null when it may not be seen or is not there yet: its frame is drawn. */
  url: string | null;
  widthPx: number;
  heightPx: number;
}

export function Picture({ picture, view }: { picture: ShownFloorPicture; view: View }) {
  const [x, y] = toScreen(view, [0, 0]);
  const size = { x, y, width: picture.widthPx * view.scale, height: picture.heightPx * view.scale };
  if (picture.url === null) return <rect {...size} className="fill-muted/40 stroke-border" />;
  return <image href={picture.url} {...size} preserveAspectRatio="none" className="dark:opacity-60" />;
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
  const line = `M.5 -6v6h${bar.width}v-6`;
  return (
    <g transform={`translate(${left} ${top})`} >
      <path d={line} className="fill-none stroke-card stroke-4" />
      <path d={line} className="fill-none stroke-foreground" />
      <text x={bar.width + 8} strokeWidth={4} className="fill-foreground stroke-card text-xs [paint-order:stroke]" data-testid="scale">{metresText(bar.metres)}</text>
    </g>
  );
}
