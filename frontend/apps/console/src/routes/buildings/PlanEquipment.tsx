// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Equipment on the flat plan: its outline as it stands there, and the symbol the dashboards use for it. The
// symbol stays upright; only the outline is turned. The sign at its corner is the one of the list, so the
// state is never said by colour alone. Nothing moves.
import type { ScadaState } from '@devicechain/widgets/scada';
import { ToggleButton } from '@/components/ui/toggle-button';
import { cn } from '@/lib/utils';
import { SymbolArt } from '../../../../../packages/widgets/src/scada-symbols';
import { DeviceMark } from './DeviceMark';
import { EquipmentMark } from './EquipmentRows';
import { deviceState } from './live';
import { lookOf, type LiveEquipment } from './live-equipment';
import { ART, TINY, type DrawnEquipment, type Spot } from './plan-symbols';
import type { Point } from './transform';

const OUTLINE: Record<ScadaState, string> = {
  running: 'fill-primary/20 stroke-primary',
  stopped: 'fill-card stroke-muted-foreground',
  fault: 'fill-destructive/25 stroke-destructive',
  unknown: 'fill-card/60 stroke-muted-foreground',
};
const RUNS = 'hsl(var(--primary))';
const FAULT = 'hsl(var(--destructive-fill))';
/** A pipe has a flow. These have none, and nothing turns. */
const STILL = { flow: 'none', motion: false } as const;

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

export function EquipmentSymbol({ body, spot, middle: [x, y], chosen, label, onChoose }: { body: LiveEquipment; spot: Spot | undefined; middle: Point; chosen: boolean; label: string; onChoose: () => void }) {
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
      {spot && (size < ART ? <EquipmentMark of={body} className={cn(size === TINY && 'size-4 border text-[9px]')} /> : (
        <span aria-hidden className={cn('relative block size-full rounded-[3px] bg-card/85', look === 'unknown' && 'text-muted-foreground')}>
          <SymbolArt symbol={body.kind} label="" paint={{ state: look, accent: look === 'fault' ? FAULT : RUNS, ...STILL, fill: body.fill }} />
          <EquipmentMark of={body} className="absolute -bottom-1 -right-1 size-4 border text-[9px]" />
        </span>
      ))}
      {spot && alarm !== 'silent' && <DeviceMark state={alarm} className="absolute -left-1.5 -top-1.5 size-4 border text-[11px]" />}
    </ToggleButton>
  );
}
