// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the plan and its editor draw the same way.
import type { MouseEvent } from 'react';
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

export function Room({ room, corners, name, over, chosen, alarm, onChoose }: { room: string; corners: Point[]; name: LabelRect | undefined; over: boolean; chosen: boolean; alarm: boolean; onChoose?: (event: MouseEvent<SVGElement>) => void }) {
  return (
    <g>
      <polygon
        points={corners.map((corner) => corner.join(',')).join(' ')}
        onClick={onChoose}
        data-room={room}
        className={cn(onChoose && 'cursor-pointer', 'stroke-muted-foreground stroke-2',
          alarm ? 'fill-destructive/15' : chosen ? 'fill-primary/20' : over ? 'fill-primary/5' : 'fill-muted', chosen && 'stroke-primary stroke-3')}
      />
      {name && <RoomName room={room} at={name} />}
    </g>
  );
}

export const RoomName = ({ room, at }: { room: string; at: LabelRect }) => (
  <text x={at.left} y={at.top + 12} className="pointer-events-none fill-foreground stroke-card text-xs font-medium [paint-order:stroke]" strokeWidth={4}>{room}</text>
);

/** Something seen from above. The arrow before its front keeps its size, so that it is seen at any zoom. */
export function Outline({ ring, middle, front, chosen }: { ring: Point[]; middle: Point; front: Point; chosen: boolean }) {
  const far = Math.hypot(front[0] - middle[0], front[1] - middle[1]) || 1;
  const [x, y] = [(front[0] - middle[0]) / far, (front[1] - middle[1]) / far];
  const arrow: Point[] = [[front[0] - y * 6, front[1] + x * 6], [front[0] + x * 10, front[1] + y * 10], [front[0] + y * 6, front[1] - x * 6]];
  return (
    <>
      <polygon data-outline points={ring.map((corner) => corner.join(',')).join(' ')} className={cn('stroke-primary', chosen ? 'fill-primary/50 stroke-3' : 'fill-primary/25 stroke-2')} />
      <polygon data-front points={arrow.map((corner) => corner.join(',')).join(' ')} className="fill-primary stroke-card" />
    </>
  );
}

/** A pipe seen from above. Its arrow sits on its longest piece and keeps its size. */
export function PipeLine({ name, way, width, chosen }: { name: string; way: Point[]; width: number; chosen: boolean }) {
  const pieces = way.slice(1).map(([x, y], i) => ({ x: (x + way[i][0]) / 2, y: (y + way[i][1]) / 2, long: Math.hypot(x - way[i][0], y - way[i][1]), turn: (Math.atan2(y - way[i][1], x - way[i][0]) * 180) / Math.PI }));
  const longest = [...pieces].sort((a, b) => b.long - a.long)[0];
  const line = { points: way.map((place) => place.join(',')).join(' '), strokeLinejoin: 'round' as const };
  return (
    <g data-pipe={name}>
      <polyline {...line} strokeWidth={width + 4} className="fill-none stroke-card" />
      <polyline {...line} strokeWidth={width + (chosen ? 1 : 0)} className={cn('fill-none', chosen ? 'stroke-primary' : 'stroke-muted-foreground')} />
      {chosen && way.slice(1, -1).map(([x, y], i) => <circle key={i} cx={x} cy={y} r={width / 2 + 3} className="fill-card stroke-primary stroke-2" />)}
      {longest?.long > 12 && <path d="M-6 -7L8 0L-6 7Z" transform={`translate(${longest.x} ${longest.y}) rotate(${longest.turn})`} className={cn('stroke-card', chosen ? 'fill-primary' : 'fill-foreground')} />}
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
