// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Places pumps, fans, valves and tanks on a floor of the draft, and the pipes between them. New equipment is part of the plan from the
// start, without a place: what was entered is still there after a look at another floor or tab.
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Move, Plus, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import type { ConfirmOptions } from '@/components/ui/confirm-dialog';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { Notice } from '@/components/ui/notice';
import { ToggleButton } from '@/components/ui/toggle-button';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/buildings';
import { BindingFields } from './BindingFields';
import {
  KINDS, MAX_EQUIPMENT, MAX_PIECES, MAX_PIPES, PORTS, SIDES, equipmentProblem, footprint, isDrawable, isPlaced, newEquipment, newPipe, pieceAt, piecesOf, pipeProblem, pipeWay, pipesOf,
  portAt, portPlace, roomOf, type Equipment, type Kind, type Metres3, type Pipe, type Port,
} from './equipment';
import { PipeFields } from './PipeFields';
import { metresText, placeText } from './plan-device';
import type { Floor, PlanDocument } from './plan-document';
import { PlanCanvas } from './PlanCanvas';
import { Field } from './PointFields';
import type { Paper } from './RoomTracer';
import type { Point } from './transform';

const PLACE = ['right', 'ahead', 'aboveFloor'] as const;
const SIZE = ['width', 'depth', 'floorHeight'] as const;
const FIELDS = 'grid grid-cols-3 items-end gap-2';

const isOpen = ([x, y]: Metres3) => Number.isNaN(x) || Number.isNaN(y);

function ListRow({ name, about, chosen, wrong, onChoose }: { name: string; about?: string; chosen: boolean; wrong: boolean; onChoose: () => void }) {
  const { t } = useTranslation('buildings');
  return (
    <li>
      <ToggleButton pressed={chosen} onClick={onChoose} className={cn('flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-start hover:bg-accent max-sm:justify-between', chosen && 'bg-accent')}>
        <span className="min-w-0 wrap-anywhere">{name}</span>
        <span className={cn('max-w-1/2 shrink-0 text-end text-xs text-muted-foreground', wrong && 'font-medium text-destructive')}>{wrong ? t('needsWork') : about}</span>
      </ToggleButton>
    </li>
  );
}

const replaced = (all: Metres3, at: number, value: number) => all.map((old, i) => (i === at ? value : old)) as unknown as Metres3;

export function PlaceEquipment({ picture, lie, plan, floor, refused = null, ask, onChange, onPipes }: Paper & {
  plan: PlanDocument;
  floor: Floor;
  /** The one whose device the server did not find. */
  refused?: Equipment | Pipe | null;
  ask: (options: ConfirmOptions) => Promise<boolean>;
  onChange: (change: (equipment: Equipment[]) => Equipment[]) => void;
  onPipes: (change: (pipes: Pipe[]) => Pipe[]) => void;
}) {
  const { t } = useTranslation('buildings');
  const [chosen, setChosen] = useState(refused?.key);
  const [seen, see] = useState(refused);
  if (refused !== seen) {
    see(refused);
    if (refused) setChosen(refused.key);
  }
  const [moving, setMoving] = useState(false);
  const [said, say] = useState('');
  const all = plan.equipment ?? [];
  const here = all.filter(({ floorKey }) => floorKey === floor.key);
  const body = here.find(({ key }) => key === chosen);
  const pipes = plan.pipes ?? [];
  const pipesHere = pipes.filter(({ floorKey }) => floorKey === floor.key);
  const pipe = pipesHere.find(({ key }) => key === chosen);
  const nameOf = (one: Equipment | Pipe) => one.label.trim() || t(`kind_${'kind' in one ? one.kind : 'pipe'}`);
  const problem = body && equipmentProblem(body, floor);
  const full = all.length >= MAX_EQUIPMENT;
  const pipesFull = pipes.length >= MAX_PIPES || piecesOf(pipes) >= MAX_PIECES;
  const joinable = here.filter(isDrawable);
  /** What the next click on the drawing gives the chosen pipe. */
  const open = pipe && (!pipe.from.port ? 'from' : !pipe.to.port ? 'to' : pipe.bends.some(isOpen) ? 'bend' : null);

  function choose(key: string | undefined) {
    setChosen(key);
    setMoving(false);
    say('');
  }
  const change = (next: Partial<Equipment>) => onChange((now) => now.map((one) => (one.key === chosen ? { ...one, ...next } : one)));
  const changePipe = (next: Partial<Pipe>) => onPipes((now) => now.map((one) => (one.key === chosen ? { ...one, ...next } : one)));
  function freeName(kind: Kind | 'pipe', used: readonly { label: string }[]) {
    let number = 1;
    while (used.some(({ label }) => label.trim() === `${t(`kind_${kind}`)} ${number}`)) number++;
    return `${t(`kind_${kind}`)} ${number}`;
  }
  function addPipe() {
    const added = newPipe(freeName('pipe', pipes), floor);
    onPipes((now) => [...now, added]);
    choose(added.key);
    say(t('pipe_from'));
  }
  function putPipe(point: Point, reach: number) {
    if (open === 'bend') {
      const at = pipe!.bends.findIndex(isOpen);
      changePipe({ bends: pipe!.bends.map((bend, i) => (i === at ? [point[0], point[1], bend[2]] : bend)) });
      return say(t('bendSet', { number: at + 1, place: placeText(point, true, t) }));
    }
    const end = portAt(joinable.filter(({ key }) => open === 'from' || key !== pipe!.from.equipmentKey), point, reach);
    if (!open) return;
    if (!end) return say(t(`pipe_${open}`));
    changePipe({ [open]: end });
    const set = t(open === 'from' ? 'pipeStarts' : 'pipeEnds', { port: t(`port_${end.port as Port}`, { name: nameOf(here.find(({ key }) => key === end.equipmentKey)!) }) });
    say(open === 'from' && !pipe!.to.port ? `${set} ${t('pipe_to')}` : set);
  }
  function removePipe() {
    onPipes((now) => now.filter(({ key }) => key !== pipe!.key));
    choose(undefined);
    say(t('roomRemoved', { name: nameOf(pipe!) }));
  }
  function add(kind: Kind) {
    const added = newEquipment(kind, freeName(kind, all), floor);
    onChange((now) => [...now, added]);
    choose(added.key);
  }
  function put([right, ahead]: Point) {
    const next: Metres3 = [right, ahead, body!.base[2]];
    change({ base: next });
    setMoving(false);
    const room = roomOf({ ...body!, base: next }, floor);
    say(room ? t('equipmentPut', { name: nameOf(body!), room: room.name }) : '');
  }
  async function remove() {
    const joined = pipesOf(plan, body!.key);
    if (joined.length > 0 && !await ask({
      title: t('removePipesTitle'),
      description: <>{t('removePipesText', { name: nameOf(body!), count: joined.length })}<span className="mt-3 block max-h-40 overflow-y-auto text-foreground">{joined.map((one) => <span key={one.key} className="block wrap-anywhere">{nameOf(one)}</span>)}</span></>,
      confirmLabel: t('removePipes'),
    })) return;
    onChange((now) => now.filter(({ key }) => key !== body!.key));
    choose(undefined);
    say(t('roomRemoved', { name: nameOf(body!) }));
  }

  return (
    <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <div className="space-y-3">
        <div role="group" aria-label={t('addEquipment')} className="flex flex-wrap items-center gap-2">
          <span aria-hidden className="text-sm text-muted-foreground">{t('addEquipment')}</span>
          {KINDS.map((kind) => <Button key={kind} size="sm" variant="outline" disabled={full} onClick={() => add(kind)}><Plus />{t(`kind_${kind}`)}</Button>)}
          <Button size="sm" variant="outline" disabled={pipesFull || joinable.length < 2} onClick={addPipe}><Plus />{t('kind_pipe')}</Button>
        </div>
        {joinable.length === 1 && <p className="text-sm text-muted-foreground">{t('pipeNeedsTwo')}</p>}
        {pipesFull && <p className="text-sm">{t('pipesFull')}</p>}
        {full && <p className="text-sm">{t('equipmentFull', { count: MAX_EQUIPMENT })}</p>}
        <PlanCanvas
          label={t('drawing')}
          picture={picture}
          lie={lie}
          rooms={floor.rooms}
          snap={false}
          marks={[
            ...joinable.map((one) => ({ key: one.key, label: nameOf(one), point: [one.base[0], one.base[1]] as const, chosen: one === body, outline: footprint(one) })),
            ...(open === 'from' || open === 'to' ? joinable.filter(({ key }) => open === 'from' || key !== pipe!.from.equipmentKey) : [])
              .flatMap((one) => PORTS.map((port) => { const [x, y] = portPlace(one, port); return { key: `${one.key} ${port}`, label: t(`portShort_${port}`), point: [x, y] as const }; })),
          ]}
          pipes={pipesHere.map((one) => ({ key: one.key, way: pipeWay(one, here).map(([x, y]) => [x, y] as const), metres: one.diameter, chosen: one === pipe }))}
          onPoint={open ? putPipe : body && (moving || !isPlaced(body)) ? put : undefined}
          onCancel={moving ? () => choose(chosen) : undefined}
          onLook={(point, reach) => choose(pieceAt(here, pipesHere, point, reach)?.key)}
          lookKeys={t('keysEquipment')}
        />
        <p role="status" className="min-h-5 text-sm">{said}</p>
      </div>
      <div className="space-y-4 text-sm">
        {body && (
          <div role="group" aria-label={nameOf(body)} className="space-y-4">
            <FormField label={t('equipmentLabel')} htmlFor="equipment-label" description={t(`kind_${body.kind}`)}><Input id="equipment-label" value={body.label} maxLength={128} onChange={(event) => change({ label: event.target.value })} /></FormField>
            {problem && <Notice role="status">{t(`equipment_${problem}`, { height: metresText(floor.height) })}</Notice>}
            <div className={FIELDS}>
              {PLACE.map((name, i) => <Field key={name} id={`equipment-${name}`} label={t(name)} value={body.base[i]} min={i === 2 ? 0 : undefined} onChange={(value) => change({ base: replaced(body.base, i, value) })} />)}
            </div>
            <div className={FIELDS}>
              {SIZE.map((name, i) => <Field key={name} id={`equipment-${name}`} label={t(name)} value={body.size[i]} min={SIDES[0]} max={SIDES[1]} onChange={(value) => change({ size: replaced(body.size, i, value) })} />)}
            </div>
            <Field id="equipment-turned" label={t('turned')} description={t('turnedHelp')} value={body.yawDegrees} min={0} max={359.999} onChange={(yawDegrees) => change({ yawDegrees })} />
            <BindingFields key={body.key} kind={body.kind} binding={body.binding} refused={body === refused} onChange={(binding) => change({ binding })} />
            <div className="flex flex-wrap gap-2">
              {isPlaced(body) && <Button size="sm" variant={moving ? 'default' : 'outline'} aria-pressed={moving} onClick={() => { setMoving(!moving); say(moving ? '' : t('equipment_place')); }}><Move />{t('moveEquipment')}</Button>}
              <Button size="sm" variant="outline" onClick={() => void remove()}><Trash2 />{t('removeEquipment')}</Button>
            </div>
          </div>
        )}
        {pipe && (
          <PipeFields key={pipe.key} pipe={pipe} name={nameOf(pipe)} problem={pipeProblem(pipe, floor, here)} floor={floor} bodies={joinable} nameOf={nameOf} full={pipesFull} refused={pipe === refused}
            onChange={(next) => { changePipe(next); say(''); }} onBend={() => say(t('pipe_bend'))} onRemove={removePipe} />
        )}
        {here.length === 0 ? <p className="text-muted-foreground">{t('noEquipment')}</p> : (
          <ul aria-label={t('tabEquipment')} className="max-h-72 space-y-1 overflow-y-auto">
            {here.map((one) => <ListRow key={one.key} name={nameOf(one)} chosen={one === body} wrong={!!equipmentProblem(one, floor)} about={roomOf(one, floor)?.name} onChoose={() => choose(one === body ? undefined : one.key)} />)}
          </ul>
        )}
        {pipesHere.length > 0 && (
          <>
            <p aria-hidden className="font-medium">{t('pipes')}</p>
            <ul aria-label={t('pipes')} className="max-h-72 space-y-1 overflow-y-auto">
              {pipesHere.map((one) => {
                const [from, to] = [one.from, one.to].map(({ equipmentKey }) => here.find(({ key }) => key === equipmentKey));
                return <ListRow key={one.key} name={nameOf(one)} chosen={one === pipe} wrong={!!pipeProblem(one, floor, here)} about={from && to && t('pipeBetween', { from: nameOf(from), to: nameOf(to) })} onChoose={() => choose(one === pipe ? undefined : one.key)} />;
              })}
            </ul>
          </>
        )}
      </div>
    </div>
  );
}
