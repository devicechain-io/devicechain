// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/zones';
import { formatExactNumber } from '@/lib/format';
import { useWidth } from './view';
import { PRISM_3D, numbersAt, placed, type ZoneDraft } from './zone';

const HEIGHT = 130;
const PAD = { left: 52, right: 14, top: 14, bottom: 22 };

/**
 * The zone from the side: a prism's two heights, or the heights of a corridor's line along its way. The
 * corridor's edge is not drawn: on a slope it lies further above the line than the radius, and near the
 * ends less far. The caption names the radius and what the zone reaches.
 */
export function HeightProfile({ draft }: { draft: ZoneDraft }) {
  const { t } = useTranslation('zones');
  const [ref, width] = useWidth<SVGSVGElement>();
  const prism = draft.kind === PRISM_3D;
  const points = placed(draft).filter((p) => prism || Number.isFinite(p.z));
  const r = Number(draft.radius) || 0;
  const [low, high] = [Number(draft.minZ), Number(draft.maxZ)];
  if (prism ? draft.minZ.trim() === '' || draft.maxZ.trim() === '' || !(low < high) : points.length < 2) return null;

  // Distance along the plan, so that a steep piece looks steep.
  const way = points.reduce<number[]>((out, p, i) => [...out, i ? out[i - 1] + Math.hypot(p.x - points[i - 1].x, p.y - points[i - 1].y) : 0], []);
  const length = (prism ? 0 : way[way.length - 1]) || 1;
  const heights = prism ? [low, high] : points.flatMap((p) => [p.z - r, p.z + r]);
  // Zero, the height of the frame's origin, is always in the picture.
  const drawn = prism ? heights : points.map((p) => p.z);
  const [bottom, top] = [Math.min(0, ...drawn), Math.max(0, ...drawn)];
  const sx = (d: number) => PAD.left + (d / length) * (width - PAD.left - PAD.right);
  const sy = (z: number) => PAD.top + ((top - z) / (top - bottom || 1)) * (HEIGHT - PAD.top - PAD.bottom);
  const marks = [...new Set(prism ? [low, high, 0] : [Math.min(...points.map((p) => p.z)), Math.max(...points.map((p) => p.z)), 0])]
    // Two labels closer than a line of text would cover each other; the first ones win.
    .filter((z, i, all) => all.slice(0, i).every((other) => Math.abs(sy(other) - sy(z)) >= 12));
  // What the zone reaches is said in words: a radius just below zero is a hair's breadth in the picture.
  const reach = (z: number) => t('metres', { value: formatExactNumber(Number(z.toFixed(6))) });
  return (
    <figure className="space-y-1">
      <figcaption className="text-xs text-muted-foreground">{prism ? t('profilePrism') : t('profileCorridor', { radius: reach(r) })} {t('profileReach', { from: reach(Math.min(...heights)), to: reach(Math.max(...heights)) })}</figcaption>
      <svg ref={ref} role="img" aria-label={t('profile')} viewBox={`0 0 ${width} ${HEIGHT}`} height={HEIGHT} className="w-full max-w-xl rounded-md border bg-card">
        <line x1={PAD.left} x2={width - PAD.right} y1={sy(0)} y2={sy(0)} className="stroke-muted-foreground" />
        {marks.map((z) => (
          <text key={z} x={PAD.left - 6} y={sy(z)} dy="0.35em" textAnchor="end" fontSize={11} className="fill-muted-foreground tabular-nums">
            {t('metres', { value: formatExactNumber(z) })}
          </text>
        ))}
        {prism ? (
          <rect x={PAD.left + 12} y={sy(high)} width={width - PAD.left - PAD.right - 24} height={sy(low) - sy(high)} strokeWidth={2} className="fill-primary/15 stroke-primary" />
        ) : (
          <>
            <polyline points={points.map((p, i) => `${sx(way[i])},${sy(p.z)}`).join(' ')} strokeWidth={2} className="fill-none stroke-primary" />
            {points.map((p, i) => (
              <g key={p.id}>
                <circle cx={sx(way[i])} cy={sy(p.z)} r={4} className="fill-primary" />
                {(i === 0 || way[i] > way[i - 1]) && (
                  <text x={sx(way[i])} y={HEIGHT - 7} textAnchor="middle" fontSize={11} className="fill-muted-foreground">
                    {numbersAt(points.filter((_, j) => way[j] === way[i]), p)}
                  </text>
                )}
              </g>
            ))}
          </>
        )}
      </svg>
    </figure>
  );
}
