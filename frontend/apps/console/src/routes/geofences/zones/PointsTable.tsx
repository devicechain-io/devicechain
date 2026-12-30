// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { BetweenHorizontalEnd, Plus, Trash2 } from 'lucide-react';
import '@/i18n/lazy/zones';
import { Button } from '@/components/ui/button';
import { IconButton } from '@/components/ui/icon-button';
import { NumberField } from '@/components/ui/number-field';
import { MAX_POINTS, PRISM_3D, REACH, newPoint, type ZoneDraft, type ZonePoint } from './zone';

const ANY_STEP = 'any';

/** Every corner or waypoint as numbers. Whatever the plan can do, this list can do from the keyboard. */
export function PointsTable({ draft, onChange, disabled }: {
  draft: ZoneDraft;
  onChange: (draft: ZoneDraft) => void;
  disabled?: boolean;
}) {
  const { t } = useTranslation('zones');
  const prism = draft.kind === PRISM_3D;
  const axes: (keyof Omit<ZonePoint, 'id'>)[] = prism ? ['x', 'y'] : ['x', 'y', 'z'];
  const full = draft.points.length >= MAX_POINTS;
  // The keyboard goes on in the row it has just added.
  const added = useRef(0);
  const insert = (at: number) => {
    const point = newPoint('', '', '');
    added.current = point.id;
    onChange({ ...draft, points: [...draft.points.slice(0, at), point, ...draft.points.slice(at)] });
  };
  const set = (id: number, axis: string, text: string) =>
    onChange({ ...draft, points: draft.points.map((p) => (p.id === id ? { ...p, [axis]: text } : p)) });
  const cell = 'px-1 py-1 first:pl-0 last:pr-0';
  return (
    <div className="space-y-2">
      <table className="w-full text-sm">
        <caption className="pb-1 text-left text-sm font-medium text-foreground">
          {t(prism ? 'corners' : 'waypoints', { count: draft.points.length, max: MAX_POINTS })}
        </caption>
        {draft.points.length > 0 && (
          <thead className="text-left text-xs text-muted-foreground">
            <tr>
              <th scope="col" className={cell}>{t('number')}</th>
              {axes.map((axis) => <th key={axis} scope="col" className={cell}>{t(`axis_${axis}`)}</th>)}
              <td className={cell} />
            </tr>
          </thead>
        )}
        <tbody>
          {draft.points.map((p, index) => (
            <tr key={p.id}>
              <th scope="row" className={`${cell} w-6 font-normal text-muted-foreground tabular-nums`}>{index + 1}</th>
              {axes.map((axis) => (
                <td key={axis} className={`${cell} min-w-14`}>
                  <NumberField
                    aria-label={t('coordinate', { point: index + 1, axis })}
                    value={p[axis]}
                    min={-REACH}
                    max={REACH}
                    step={ANY_STEP}
                    disabled={disabled}
                    emptyOnInvalid
                    autoFocus={axis === 'x' && p.id === added.current}
                    onValueChange={(text) => set(p.id, axis, text)}
                  />
                </td>
              ))}
              <td className={`${cell} w-0 whitespace-nowrap`}>
                <IconButton size="md" label={t('insertAfter', { point: index + 1 })} disabled={disabled || full} onClick={() => insert(index + 1)}>
                  <BetweenHorizontalEnd className="size-4" />
                </IconButton>
                <IconButton size="md" label={t('removePoint', { point: index + 1 })} disabled={disabled} onClick={() => onChange({ ...draft, points: draft.points.filter((q) => q.id !== p.id) })}>
                  <Trash2 className="size-4" />
                </IconButton>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      <Button variant="outline" size="sm" disabled={disabled || full} onClick={() => insert(draft.points.length)}>
        <Plus size={14} /> {t(prism ? 'addCorner' : 'addWaypoint')}
      </Button>
    </div>
  );
}
