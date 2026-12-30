// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One pipe in words and numbers: from which port to which, its bends, and what flows through it. Everything
// a click on the drawing does can be done here too.
import { useTranslation } from 'react-i18next';
import { Plus, Trash2, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { FormField } from '@/components/ui/form-field';
import { IconButton } from '@/components/ui/icon-button';
import { Input } from '@/components/ui/input';
import { Notice } from '@/components/ui/notice';
import { NumberField } from '@/components/ui/number-field';
import { Select, SelectItem } from '@/components/ui/select';
import '@/i18n/lazy/buildings';
import { BindingFields } from './BindingFields';
import { DIAMETER, MAX_BENDS, PORTS, pipeWay, type Equipment, type Metres3, type Pipe, type PipeEnd, type PipeProblem, type Port } from './equipment';
import { metresText } from './plan-device';
import type { Floor } from './plan-document';
import { Field } from './PointFields';

const ANY_STEP = 'any';
const ENDS = ['from', 'to'] as const;
const AXES = [0, 1, 2] as const;
const ROW = 'grid grid-cols-[1.25rem_repeat(3,minmax(0,1fr))_2rem] items-center gap-2';

// Neither a key nor a port has a space in it.
const written = ({ equipmentKey, port }: PipeEnd) => (port ? `${equipmentKey} ${port}` : '');
const read = (text: string): PipeEnd => { const [equipmentKey, port = ''] = text.split(' '); return { equipmentKey, port: port as Port | '' }; };

export function PipeFields({ pipe, name, problem, floor, bodies, nameOf, full, refused, onChange, onBend, onRemove }: {
  pipe: Pipe;
  name: string;
  problem: PipeProblem | null;
  floor: Floor;
  /** What it can be joined to. */
  bodies: readonly Equipment[];
  nameOf: (body: Equipment) => string;
  /** The building can have no more pieces of pipe. */
  full: boolean;
  refused: boolean;
  onChange: (next: Partial<Pipe>) => void;
  /** A bend was added, without a place yet. */
  onBend: () => void;
  onRemove: () => void;
}) {
  const { t } = useTranslation('buildings');
  const { bends } = pipe;
  function addBend() {
    const before = bends[bends.length - 1] ?? pipeWay({ ...pipe, bends: [] }, bodies)[0];
    onChange({ bends: [...bends, [NaN, NaN, before?.[2] ?? 0]] });
    onBend();
  }
  return (
    <div role="group" aria-label={name} className="space-y-4">
      <FormField label={t('pipeLabel')} htmlFor="pipe-label"><Input id="pipe-label" value={pipe.label} maxLength={128} onChange={(event) => onChange({ label: event.target.value })} /></FormField>
      {problem && <Notice role="status">{t(problem, { height: metresText(floor.height) })}</Notice>}
      {ENDS.map((end) => (
        <FormField key={end} label={t(`pipeEnd_${end}`)}>
          <Select value={written(pipe[end])} onChange={(text) => onChange({ [end]: read(text) })}>
            {!pipe[end].port && <SelectItem value="">{t('portChoose')}</SelectItem>}
            {bodies.flatMap((body) => PORTS.map((port) => <SelectItem key={`${body.key} ${port}`} value={written({ equipmentKey: body.key, port })}>{t(`port_${port}`, { name: nameOf(body) })}</SelectItem>))}
          </Select>
        </FormField>
      ))}
      <Field id="pipe-diameter" label={t('diameter')} value={pipe.diameter} min={DIAMETER[0]} max={DIAMETER[1]} onChange={(diameter) => onChange({ diameter })} />
      <div role="group" aria-label={t('bends')} className="space-y-2">
        <p aria-hidden className="font-medium">{t('bends')}</p>
        {bends.length > 0 && <div className={`${ROW} text-xs text-muted-foreground`} aria-hidden><span /><span>{t('right')}</span><span>{t('ahead')}</span><span>{t('up')}</span></div>}
        {bends.map((bend, i) => (
          <div key={i} className={ROW}>
            <span aria-hidden className="tabular-nums text-muted-foreground">{i + 1}</span>
            {AXES.map((axis) => (
              <NumberField key={axis} aria-label={t(`metres_${axis}`, { name: t('bend', { number: i + 1 }) })} value={Number.isNaN(bend[axis]) ? '' : String(bend[axis])} step={ANY_STEP} emptyOnInvalid className="h-9 min-w-0 px-2"
                onValueChange={(text) => onChange({ bends: bends.map((one, at) => (at === i ? one.map((old, n) => (n === axis ? (text === '' ? NaN : Number(text)) : old)) as unknown as Metres3 : one)) })} />
            ))}
            <IconButton size="md" label={t('bendRemove', { number: i + 1 })} onClick={() => onChange({ bends: bends.filter((_, at) => at !== i) })}><X size={16} /></IconButton>
          </div>
        ))}
        <Button size="sm" variant="outline" disabled={full || bends.length >= MAX_BENDS} onClick={addBend}><Plus />{t('bendAdd')}</Button>
        <p className="text-xs text-muted-foreground">{t('bendsHelp')}</p>
      </div>
      <BindingFields kind="pipe" binding={pipe.binding} refused={refused} onChange={(binding) => onChange({ binding })} />
      <Button size="sm" variant="outline" onClick={onRemove}><Trash2 />{t('removeEquipment')}</Button>
    </div>
  );
}
