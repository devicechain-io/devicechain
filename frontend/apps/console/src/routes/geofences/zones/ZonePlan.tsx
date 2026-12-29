// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { PointerEvent } from 'react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Maximize, ZoomIn, ZoomOut } from 'lucide-react';
import '@/i18n/lazy/zones';
import { IconButton } from '@/components/ui/icon-button';
import { PlanFrame } from './PlanFrame';
import { fitView, gridStep, toMetres, type View } from './view';
import { MAX_POINTS, PRISM_3D, REACH, newPoint, numbersAt, placed, type ZoneDraft } from './zone';

/** The shape on a plan: a prism's outline, or the ground a corridor's radius covers. */
export function ZoneShape({ draft }: { draft: ZoneDraft }) {
  const points = placed(draft).map((p) => `${p.x},${-p.y}`).join(' ');
  if (draft.kind === PRISM_3D) {
    return <polygon points={points} vectorEffect="non-scaling-stroke" strokeWidth={2} className="fill-primary/15 stroke-primary" />;
  }
  return (
    <>
      <polyline points={points} strokeWidth={2 * Number(draft.radius)} strokeLinecap="round" strokeLinejoin="round" className="fill-none stroke-primary/20" />
      <polyline points={points} vectorEffect="non-scaling-stroke" strokeWidth={2} className="fill-none stroke-primary" />
    </>
  );
}

/** Half the width of a point's mark in pixels: round for one number, longer for several. */
const half = (label: string) => 9 + 3 * Math.max(0, label.length - 2);

/** The view that shows all of a zone, a corridor's radius included. */
export const fitOf = (draft: ZoneDraft) => fitView(placed(draft), Number(draft.radius) || 0);

/**
 * The plan of a zone. With onChange, a click adds a point after the last one and a point can be
 * dragged. The list of numbers beside it does all of this without a pointer.
 */
export function ZonePlan({ draft, view: given, onView, onChange }: {
  draft: ZoneDraft;
  view?: View;
  onView?: (view: View) => void;
  onChange?: (draft: ZoneDraft) => void;
}) {
  const { t } = useTranslation('zones');
  const [dragging, setDragging] = useState<number | null>(null);
  const view = given ?? fitOf(draft);
  const points = placed(draft);
  // A pointer places whole tenths of a grid square; finer numbers are typed.
  const snap = gridStep(view.span) / 10;
  const text = (v: number) => String(Number((Math.round(Math.min(REACH, Math.max(-REACH, v)) / snap) * snap).toFixed(3)));
  const at = (event: { clientX: number; clientY: number }, element: Element) => {
    const { x, y } = toMetres(view, (element.closest('svg') ?? element).getBoundingClientRect(), event);
    return { x: text(x), y: text(y) };
  };
  const drag = (event: PointerEvent<SVGGElement>) => {
    if (dragging === null || !onChange) return;
    // Only the place moves. A waypoint's height is its own and stays.
    const to = at(event, event.currentTarget);
    onChange({ ...draft, points: draft.points.map((p) => (p.id === dragging ? { ...p, ...to } : p)) });
  };
  return (
    <div className="space-y-2">
      <PlanFrame
        view={view}
        role="img"
        aria-label={t(draft.kind === PRISM_3D ? 'planPrism' : 'planCorridor', { count: points.length })}
        data-testid="zone-plan"
        style={onChange && { cursor: 'crosshair' }}
        onClick={onChange && ((event) => {
          if (draft.points.length >= MAX_POINTS) return;
          const { x, y } = at(event, event.currentTarget);
          const height = draft.kind === PRISM_3D ? '' : (draft.points[draft.points.length - 1]?.z ?? '0');
          onChange({ ...draft, points: [...draft.points, newPoint(x, y, height)] });
        })}
      >
        {(px) => (
          <>
            <ZoneShape draft={draft} />
            {points.map((p) => ({ ...p, label: numbersAt(points, p) })).map((p) => (
              <g
                key={p.id}
                data-testid={`zone-point-${p.index + 1}`}
                // Only a point takes the finger, so a phone still scrolls over the plan.
                style={onChange && { cursor: 'move', touchAction: 'none' }}
                onClick={(event) => event.stopPropagation()}
                onPointerDown={onChange && ((event) => {
                  event.currentTarget.setPointerCapture?.(event.pointerId);
                  setDragging(p.id);
                })}
                onPointerMove={drag}
                onPointerUp={() => setDragging(null)}
                onPointerCancel={() => setDragging(null)}
              >
                <circle cx={p.x} cy={-p.y} r={16 * px} className="fill-transparent" />
                <rect x={p.x - half(p.label) * px} y={-p.y - 9 * px} width={2 * half(p.label) * px} height={18 * px} rx={9 * px} strokeWidth={2} vectorEffect="non-scaling-stroke" className="fill-card stroke-primary" />
                <text x={p.x} y={-p.y} dy="0.35em" textAnchor="middle" fontSize={10 * px} className="fill-foreground font-medium">{p.label}</text>
              </g>
            ))}
          </>
        )}
      </PlanFrame>
      {onView && (
        <div className="flex items-center gap-1">
          <IconButton size="md" label={t('zoomIn')} onClick={() => onView({ ...view, span: Math.max(1, view.span / 1.5) })}><ZoomIn className="size-4" /></IconButton>
          <IconButton size="md" label={t('zoomOut')} onClick={() => onView({ ...view, span: Math.min(4 * REACH, view.span * 1.5) })}><ZoomOut className="size-4" /></IconButton>
          <IconButton size="md" label={t('fit')} onClick={() => onView(fitOf(draft))}><Maximize className="size-4" /></IconButton>
          <span className="text-xs text-muted-foreground">{t('axes')}</span>
        </div>
      )}
    </div>
  );
}
