// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The same points as in the drawing, as numbers that can be typed.
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { FormField } from '@/components/ui/form-field';
import { IconButton } from '@/components/ui/icon-button';
import { NumberField } from '@/components/ui/number-field';
import '@/i18n/lazy/buildings';
import { mm, type Point } from './transform';

const ANY_STEP = 'any';

/** A number under its name. A cleared one stays so, as not a number: the plan is not saved with it. */
export function Field({ id, label, description, value, min, max, onChange }: { id: string; label: string; description?: string; value: number; min?: number; max?: number; onChange: (value: number) => void }) {
  return (
    <FormField label={label} htmlFor={id} description={description}>
      <NumberField id={id} value={Number.isNaN(value) ? '' : String(value)} min={min} max={max} step={ANY_STEP} emptyOnInvalid onValueChange={(text) => onChange(text === '' ? NaN : Number(text))} />
    </FormField>
  );
}

export type OpenPlace = readonly [number | '', number | ''];

/** One place, right and ahead of the plan's zero point. */
export function PlaceFields({ name, point, pixels, onChange }: { name: string; point: OpenPlace; pixels?: boolean; onChange: (point: OpenPlace) => void }) {
  const { t } = useTranslation('buildings');
  return ([0, 1] as const).map((axis) => (
    <NumberField
      key={axis}
      aria-label={t(`${pixels ? 'pixels' : 'metres'}_${axis}`, { name })}
      value={String(point[axis])}
      step={ANY_STEP}
      emptyOnInvalid
      className="h-9 min-w-0"
      onValueChange={(text) => {
        const value = text === '' ? '' : mm(Number(text));
        onChange(axis === 0 ? [value, point[1]] : [point[0], value]);
      }}
    />
  ));
}

export const isPlace = (point: OpenPlace): point is Point => point[0] !== '' && point[1] !== '';

const opened = ([x, y]: Point): OpenPlace => [Number.isNaN(x) ? '' : x, Number.isNaN(y) ? '' : y];
const kept = ([x, y]: OpenPlace): Point => [x === '' ? NaN : x, y === '' ? NaN : y];

/** A corner that is cleared stays so, as not a number: the caller refuses it instead of keeping the old one. */
export function PointFields({ ring, onChange }: { ring: readonly Point[]; onChange: (ring: Point[]) => void }) {
  const { t } = useTranslation('buildings');
  const [next, setNext] = useState<OpenPlace>(['', '']);
  const row = 'grid grid-cols-[1.5rem_minmax(0,1fr)_minmax(0,1fr)_auto] items-center gap-2';
  return (
    <div className="space-y-1.5 text-sm" role="group" aria-label={t('corners')}>
      <div className={`${row} text-xs text-muted-foreground`} aria-hidden><span /><span>{t('right')}</span><span>{t('ahead')}</span><span className="w-8" /></div>
      {ring.map((point, i) => (
        <div key={i} className={row}>
          <span className="tabular-nums text-muted-foreground">{i + 1}</span>
          <PlaceFields name={t('corner', { number: i + 1 })} point={opened(point)} onChange={(to) => onChange(ring.map((p, j) => (j === i ? kept(to) : p)))} />
          <IconButton size="md" label={t('removeCorner', { number: i + 1 })} onClick={() => onChange(ring.filter((_, j) => j !== i))}><X size={16} /></IconButton>
        </div>
      ))}
      <div className={row}>
        <Plus size={16} aria-hidden className="text-muted-foreground" />
        <PlaceFields name={t('newCorner')} point={next} onChange={setNext} />
        <Button variant="outline" size="sm" disabled={!isPlace(next)} onClick={() => {
          if (isPlace(next)) onChange([...ring, next]);
          setNext(['', '']);
        }}>{t('addCorner')}</Button>
      </div>
    </div>
  );
}
