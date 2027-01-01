// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Draws and changes the rooms of a floor over its picture.
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Pencil, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { Notice } from '@/components/ui/notice';
import { ToggleButton } from '@/components/ui/toggle-button';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/buildings';
import { AreaLink } from './AreaLink';
import type { ShownFloorPicture } from './PlanParts';
import { PlanCanvas } from './PlanCanvas';
import { PointFields } from './PointFields';
import { placeText } from './plan-device';
import { overlapping } from './ifc/overlapping';
import { isBlank, ringProblem, type Ring, type RingProblem } from './rings';
import { reachesOutside, type Backdrop, type Point } from './transform';

export interface TracedRoom {
  key: string;
  name: string;
  polygon: Ring;
  kind: 'ROOM';
  /** The Area it stands for, when someone linked one. */
  area?: { id: string; token: string };
}

/** The paper the rooms are drawn on. Its picture may be missing; its size is known. */
export interface Paper {
  picture: ShownFloorPicture;
  lie: Backdrop;
}

/** The floor whose rooms are shown under this one's. */
export interface Under {
  name: string;
  rings: readonly Ring[];
}

/** What is wrong with a room as it is now. */
type RoomProblem = 'unnamed' | 'outside' | RingProblem;

/** What is wrong with each outline by itself: only a changed one is looked at again. */
const alone = new WeakMap<Ring, { problem: RingProblem | null }>();
function wrongAlone(ring: Ring) {
  const known = alone.get(ring) ?? { problem: ringProblem(ring, []) };
  alone.set(ring, known);
  return known.problem;
}

/** The outlines that were last looked at together: the page and its list ask for the same ones, and a new name changes none. */
let last: { rings: readonly Ring[]; over: ReadonlySet<Ring> } = { rings: [], over: new Set() };
function overlaid(rings: readonly Ring[]): ReadonlySet<Ring> {
  if (rings.length === last.rings.length && rings.every((ring, i) => ring === last.rings[i])) return last.over;
  // One of two rooms is found from the front and the other from the back.
  const back = [...rings].reverse();
  const found = overlapping(rings);
  const all = found.size === 0 ? [] : [rings, back].flatMap((of, i) => [...(i === 0 ? found : overlapping(back))].map(([at, why]) => ({ ring: of[at], why })));
  const sure = all.filter(({ why }) => why === 'overlaps');
  last = { rings, over: new Set((sure.length > 0 ? sure : all).map(({ ring }) => ring)) };
  return last.over;
}

/** What is wrong with the rooms of a floor as they are now. Those without an entry can stay. */
export function roomProblems(rooms: readonly TracedRoom[], { lie, picture }: Paper): ReadonlyMap<TracedRoom, RoomProblem> {
  const over = overlaid(rooms.flatMap(({ polygon }) => (wrongAlone(polygon) ? [] : [polygon])));
  return new Map(rooms.flatMap((room) => {
    const problem = !room.name.trim() ? 'unnamed' : wrongAlone(room.polygon) ?? (over.has(room.polygon) ? 'overlaps' : reachesOutside(room.polygon, lie, picture) ? 'outside' : null);
    return problem ? [[room, problem] as const] : [];
  }));
}

/** A room the server refused, as it was then: a changed room is another object, and no longer refused. */
export interface RefusedRoom {
  room: TracedRoom;
  problem: 'corners' | 'outside' | 'crosses' | 'overlaps' | 'area' | 'refused';
}

const same = (a: Point, b: Point) => a[0] === b[0] && a[1] === b[1];

export function RoomTracer({ picture, lie, under, rooms, refused = null, outline: ring, onOutline: setRing, onChange }: Paper & {
  under?: Under;
  rooms: readonly TracedRoom[];
  refused?: RefusedRoom | null;
  /** The room being drawn. The page keeps it, so that it is still there after a look at another tab. */
  outline?: Point[];
  onOutline: (outline: Point[] | undefined) => void;
  onChange: (rooms: TracedRoom[]) => void;
}) {
  const { t } = useTranslation('buildings');
  const [chosen, choose] = useState<string>();
  const [said, say] = useState('');
  const room = rooms.find((r) => r.key === chosen);
  const [seen, see] = useState<RefusedRoom | null>(null);
  if (refused !== seen) {
    see(refused);
    if (refused) choose(refused.room.key);
  }
  const problems = roomProblems(rooms, { picture, lie });
  const wrongWith = (r: TracedRoom) => problems.get(r) ?? (refused?.room === r ? refused.problem : null);
  const problem = room && wrongWith(room);
  const change = (next: Partial<TracedRoom>) => onChange(rooms.map((r) => (r === room ? { ...r, ...next } : r)));

  function start() {
    choose(undefined);
    setRing([]);
    say(t('drawStarted'));
  }
  function stop() {
    setRing(undefined);
    say(t('drawStopped'));
  }
  function close(corners: Ring) {
    const wrong = ringProblem(corners, rooms.map((r) => r.polygon));
    if (wrong) return say(t(`problem_${wrong}`));
    let number = rooms.length + 1;
    while (rooms.some((r) => r.name === t('roomNumber', { number }))) number++;
    const added: TracedRoom = { key: `room-${crypto.randomUUID().slice(0, 8)}`, name: t('roomNumber', { number }), kind: 'ROOM', polygon: corners };
    onChange([...rooms, added]);
    setRing(undefined);
    choose(added.key);
    say(t('roomClosed', { name: added.name }));
  }
  function add(point: Point) {
    if (!ring) return;
    if (ring.length > 2 && same(ring[0], point)) return close(ring);
    if (ring.some((p) => same(p, point))) return say(t('problem_twice'));
    setRing([...ring, point]);
    say(t('cornerSet', { number: ring.length + 1, place: placeText(point, true, t) }));
  }
  function undo() {
    setRing(ring?.slice(0, -1));
    say(t('cornerTaken'));
  }

  return (
    <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          {ring ? (
            <>
              <Button size="sm" disabled={ring.length < 3} onClick={() => close(ring)}>{t('closeRoom')}</Button>
              <Button size="sm" variant="outline" disabled={ring.length === 0} onClick={undo}>{t('undoCorner')}</Button>
              <Button size="sm" variant="outline" onClick={stop}>{t('stopDrawing')}</Button>
            </>
          ) : <Button size="sm" variant="outline" onClick={start}><Pencil />{t('drawRoom')}</Button>}
        </div>
        <PlanCanvas
          label={t('drawing')}
          picture={picture}
          lie={lie}
          rooms={[...rooms]}
          under={under?.rings}
          chosen={chosen}
          onChoose={choose}
          drawing={ring}
          onPoint={ring && add}
          onUndo={ring && undo}
          onCancel={ring && stop}
          onMoveCorner={room && !room.polygon.some(isBlank) ? ((index, point) => change({ polygon: room.polygon.map((p, i) => (i === index ? point : p)) })) : undefined}
        />
        {under && <p className="text-xs text-muted-foreground">{t('underlay', { name: under.name })}</p>}
        <p role="status" className="min-h-5 text-sm">{said}</p>
      </div>
      <div className="space-y-4">
        {ring ? <PointFields ring={ring} onChange={setRing} />
          : room ? (
            <>
              <FormField label={t('roomName')} htmlFor="room-name"><Input id="room-name" value={room.name} maxLength={128} onChange={(event) => { change({ name: event.target.value }); say(''); }} /></FormField>
              {problem && problem !== 'area' && <Notice role="status">{t(`problem_${problem}`)}</Notice>}
              <AreaLink area={room.area} refused={problem === 'area'} onChange={(area) => change({ area })} />
              <PointFields key={room.key} ring={room.polygon} onChange={(polygon) => change({ polygon })} />
              <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="outline" onClick={() => { choose(undefined); say(''); }}>{t('roomDone')}</Button>
                <Button size="sm" variant="outline" onClick={() => { onChange(rooms.filter((r) => r !== room)); choose(undefined); say(t('roomRemoved', { name: room.name })); }}><Trash2 />{t('removeRoom')}</Button>
              </div>
            </>
          ) : rooms.length === 0 ? <p className="text-sm text-muted-foreground">{t('noRooms')}</p>
            : (
              <ul aria-label={t('rooms')} className="max-h-96 space-y-1 overflow-y-auto">
                {rooms.map((r) => {
                  const wrong = wrongWith(r);
                  return (
                    <li key={r.key}>
                      <ToggleButton pressed={false} onClick={() => choose(r.key)} className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-start text-sm hover:bg-accent max-sm:justify-between">
                        <span className="min-w-0 wrap-anywhere">{r.name}</span>
                        <span className={cn('shrink-0 text-xs text-muted-foreground', wrong && 'font-medium text-destructive')}>{wrong ? t('needsWork') : t('cornerCount', { count: r.polygon.length })}</span>
                      </ToggleButton>
                    </li>
                  );
                })}
              </ul>
            )}
      </div>
    </div>
  );
}
