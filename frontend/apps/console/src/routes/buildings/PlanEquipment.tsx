// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Equipment and pipes on the flat plan: its outline as it stands there, and the symbol the dashboards use for it. The
// symbol stays upright; only the outline is turned. The sign at its corner is the one of the list, so the
// state is never said by colour alone. Nothing moves.
import type { MouseEvent } from 'react';
import type { ScadaState } from '@devicechain/widgets/scada';
import { ToggleButton } from '@/components/ui/toggle-button';
import { cn } from '@/lib/utils';
import { SymbolArt } from '../../../../../packages/widgets/src/scada-symbols';
import { DeviceMark } from './DeviceMark';
import { EquipmentMark } from './EquipmentRows';
import { deviceState } from './live';
import { lookOf, type LivePiece, type SymbolState } from './live-equipment';
import { ART, TINY, piecesOn, type DrawnEquipment, type DrawnPipe, type Sign, type Spot } from './plan-symbols';
import type { Point } from './transform';

const OUTLINE: Record<ScadaState, string> = {
  running: 'fill-primary/20 stroke-primary',
  stopped: 'fill-card stroke-muted-foreground',
  fault: 'fill-destructive/25 stroke-destructive',
  unknown: 'fill-card/60 stroke-muted-foreground',
};
const RUNS = 'hsl(var(--primary))';
const FAULT = 'hsl(var(--destructive-fill))';
/** The same still drawing on the plan and while trying a binding in the editor. */
export function BindingArt({ piece }: { piece: LivePiece | SymbolState }) {
  const state = lookOf(piece);
  const fill = piece.kind === 'tank' ? piece.fill : undefined;
  const flow = piece.kind === 'pipe' ? piece.flow : 'none';
  return <SymbolArt symbol={piece.kind} label="" paint={{ state, accent: state === 'fault' ? FAULT : RUNS, motion: false, flow, fill }} />;
}

const pointsOf = (ring: readonly Point[]) => ring.map((corner) => corner.join(',')).join(' ');

/** Without a `spot` for a symbol the outline alone has to tell. */
export function Footprint({ body, ring, front, middle, side, spot, chosen }: DrawnEquipment & { front: Point; spot: Spot | undefined; chosen: boolean }) {
  const look = lookOf(body);
  const far = Math.hypot(front[0] - middle[0], front[1] - middle[1]) || 1;
  const [x, y] = [(front[0] - middle[0]) / far, (front[1] - middle[1]) / far];
  const arrow: Point[] = [[front[0] - y * 4, front[1] + x * 4], [front[0] + x * 6, front[1] + y * 6], [front[0] + y * 4, front[1] - x * 4]];
  return (
    <g data-footprint={body.key} data-look={look} className="pointer-events-none">
      <polygon points={pointsOf(ring)} strokeDasharray={body.gap ? '4 3' : undefined}
        className={cn(OUTLINE[look], 'stroke-2', !spot && look === 'running' && 'fill-primary', !spot && look === 'fault' && 'fill-destructive', chosen && 'stroke-foreground stroke-3')} />
      {side >= TINY && <polygon points={pointsOf(arrow)} className="fill-muted-foreground" />}
      {spot && (spot.left !== middle[0] || spot.top !== middle[1]) && <path d={`M${middle.join(' ')}L${spot.left} ${spot.top}`} className="stroke-foreground" />}
    </g>
  );
}

const PIPE: Record<ScadaState, string> = { running: 'stroke-primary', stopped: 'stroke-muted-foreground', fault: 'stroke-destructive', unknown: 'stroke-muted-foreground' };
/** So long a piece has room for arrows beside the sign. */
const ROOMY = 48;

/** From above: a line with small arrows the way it flows, none while nothing does, and broken while that is not known. */
export function PipeRun({ pipe, way, width, sign, chosen, reach, onPress }: DrawnPipe & { sign: Sign | undefined; chosen: boolean; reach: number; onPress?: (event: MouseEvent<SVGElement>) => void }) {
  const line = { points: pointsOf(way), strokeLinejoin: 'round' as const };
  const look = lookOf(pipe);
  const risers = way.filter(([x, y], i) => i > 0 && x === way[i - 1][0] && y === way[i - 1][1]);
  const back = pipe.flow === 'reverse' ? 180 : 0;
  return (
    <g data-pipe={pipe.key} data-look={look} data-flow={pipe.flow}>
      <polyline {...line} strokeWidth={width + (chosen ? 6 : 3)} className={cn('fill-none', chosen ? 'stroke-foreground' : 'stroke-card')} />
      {chosen && <polyline {...line} strokeWidth={width + 2} className="fill-none stroke-card" />}
      <polyline {...line} strokeWidth={width} strokeDasharray={look === 'unknown' ? '7 5' : undefined} className={cn('fill-none', PIPE[look])} />
      {risers.map(([x, y], i) => <circle key={i} cx={x} cy={y} r={width / 2 + 2.5} className={cn('fill-card stroke-2', PIPE[look])} />)}
      {pipe.flow !== 'none' && piecesOn(way).filter(({ long }) => long >= ROOMY).flatMap(({ from, to, turn }, i) => [0.15, 0.85].map((part) => (
        <path key={`${i} ${part}`} data-arrow d="M-4 -5L5 0L-4 5Z" transform={`translate(${from[0] + (to[0] - from[0]) * part} ${from[1] + (to[1] - from[1]) * part}) rotate(${turn + back})`} className="fill-foreground stroke-card" />
      )))}
      {sign?.to && <path d={`M${sign.to.join(' ')}L${sign.left} ${sign.top}`} className="stroke-foreground" />}
      <polyline {...line} strokeWidth={width + 2 * reach} onClick={onPress} className={cn('fill-none stroke-transparent', onPress && 'cursor-pointer')} />
    </g>
  );
}

/** The button of a piece of equipment, or of a pipe with the way it flows as the `turn` of its sign. */
export function EquipmentSymbol({ body, spot, middle: [x, y], chosen, label, onChoose }: { body: LivePiece; spot: (Spot & { turn?: number }) | undefined; middle: Point; chosen: boolean; label: string; onChoose: () => void }) {
  const look = lookOf(body);
  const alarm = deviceState(body.alarms, undefined);
  const { left, top, size } = spot ?? { left: x, top: y, size: TINY };
  return (
    <ToggleButton
      pressed={chosen}
      aria-label={label}
      data-body={body.key}
      onClick={onChoose}
      className={cn('absolute flex -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-[3px] focus-visible:ring-2 focus-visible:ring-offset-2 max-sm:min-h-4 max-sm:min-w-4',
        // Too small to be hit, or no symbol at all: only the keyboard comes here, and the drawing takes a click.
        !(size > TINY) && 'pointer-events-none',
        (chosen || look === 'fault' || body.alarms.length > 0) && 'z-5', chosen && 'z-10 outline-2 outline-offset-2 outline-ring')}
      style={{ left, top, width: size, height: size }}
    >
      {spot && (body.kind === 'pipe' || size < ART ? <EquipmentMark of={body} turn={spot.turn} className={cn(size === TINY && 'size-4 border text-[9px]')} /> : (
        <span aria-hidden className={cn('relative block size-full rounded-[3px] bg-card/85', look === 'unknown' && 'text-muted-foreground')}>
          <BindingArt piece={body} />
          <EquipmentMark of={body} className="absolute -bottom-1 -right-1 size-4 border text-[9px]" />
        </span>
      ))}
      {spot && alarm !== 'silent' && <DeviceMark state={alarm} className="absolute -left-1.5 -top-1.5 size-4 border text-[11px]" />}
    </ToggleButton>
  );
}
