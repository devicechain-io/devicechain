// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What a floor of the draft is called and where it lies. With several floors also adding and removing one.
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ArrowDownToLine, ArrowUpToLine, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { Input } from '@/components/ui/input';
import { NumberField } from '@/components/ui/number-field';
import '@/i18n/lazy/buildings';
import type { Floor } from './plan-document';

const ANY_STEP = 'any';
/** A cleared or unreadable number is kept as not a number: the page refuses it instead of keeping the old one. */
const shown = (metres: number) => (Number.isNaN(metres) ? '' : String(metres));
const read = (text: string) => (text === '' ? NaN : Number(text));

export function FloorFields({ floor, several, onChange }: { floor: Floor; several: boolean; onChange: (change: Partial<Floor>) => void }) {
  const { t } = useTranslation('buildings');
  const ground = floor.order === 0;
  // A plan with one floor shows no short name, unless its missing one is what keeps the plan from being saved.
  const [shortMissing] = useState(!floor.short.trim());
  return (
    <FormRow>
      <FormField label={t('floorName')} htmlFor="floor-name"><Input id="floor-name" value={floor.name} maxLength={128} onChange={(event) => onChange({ name: event.target.value })} /></FormField>
      {(several || shortMissing) && <FormField label={t('floorShort')} htmlFor="floor-short"><Input id="floor-short" value={floor.short} maxLength={16} onChange={(event) => onChange({ short: event.target.value })} /></FormField>}
      {several && (
        <FormField label={t('floorElevation')} htmlFor="floor-elevation" description={t(ground ? 'groundFixed' : 'elevationHelp')}>
          <NumberField id="floor-elevation" value={shown(floor.z)} min={-10_000} max={10_000} step={ANY_STEP} emptyOnInvalid disabled={ground} onValueChange={(text) => onChange({ z: read(text) })} />
        </FormField>
      )}
      <FormField label={t('floorHeight')} htmlFor="floor-height"><NumberField id="floor-height" value={shown(floor.height)} min={0.1} max={10_000} step={ANY_STEP} emptyOnInvalid onValueChange={(text) => onChange({ height: read(text) })} /></FormField>
    </FormRow>
  );
}

export function FloorButtons({ full, removable, onAdd, onRemove }: { full: boolean; removable: boolean; onAdd: (above: boolean) => void; onRemove: () => void }) {
  const { t } = useTranslation('buildings');
  return (
    <div className="mt-4 flex flex-wrap gap-2">
      <Button size="sm" variant="outline" disabled={full} onClick={() => onAdd(true)}><ArrowUpToLine />{t('addAbove')}</Button>
      <Button size="sm" variant="outline" disabled={full} onClick={() => onAdd(false)}><ArrowDownToLine />{t('addBelow')}</Button>
      {removable && <Button size="sm" variant="outline" onClick={onRemove}><Trash2 />{t('removeFloor')}</Button>}
    </div>
  );
}
