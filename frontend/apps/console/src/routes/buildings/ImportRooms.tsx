// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Rooms from an IFC file: it is read in this browser, looked at, and only then taken into the draft. The
// file is never sent anywhere, and nothing here writes to the server: that is what Save does.
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { FileBox } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { FilePicker } from '@/components/ui/file-picker';
import { Notice } from '@/components/ui/notice';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { SectionPanel } from '@/components/ui/section-panel';
import { Spinner } from '@/components/ui/spinner';
import { ToggleButton } from '@/components/ui/toggle-button';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/buildings';
import type { Taken } from './ifc/compare';
import { heightsFrom, isEmpty, paper, plainLandmarks, type Landmark, type Refused } from './ifc/preview';
import { overlapping } from './ifc/overlapping';
import { readFile, type FileAnswer, type FileProblem, type Storey } from './ifc/read-file';
import { floorOf, mayTake, staged, type Staged } from './ifc/storeys';
import { metresText } from './plan-device';
import { hasPicture, lieOf, underOf, type FileWork, type OpenLandmark, type PlanDocument, type StoreyWork } from './plan-document';
import { PlanCanvas } from './PlanCanvas';
import { PlaceFields, isPlace, type OpenPlace } from './PointFields';
import { isBlank } from './rings';
import type { Point } from './transform';

const PROBLEMS = { large: 'ifcLarge', slow: 'ifcSlow', unavailable: 'ifcUnavailable', failed: 'ifcFailed' } as const;

/** What a person can do about it is in the drawing program, so some reasons are told as one. */
const REASONS = {
  storey: 'ifcNoStorey', place: 'ifcNoPlace', missing: 'ifcNoOutline', parts: 'ifcParts', shape: 'ifcShape', holes: 'ifcHoles', curves: 'ifcCurves',
  tilted: 'ifcTilted', corners: 'ifcCorners', few: 'ifcCorners', many: 'ifcCorners', unnamed: 'ifcUnnamed', outside: 'ifcOutside', crosses: 'ifcCrosses',
  blank: 'ifcCrosses', overlaps: 'ifcOverlaps', budget: 'ifcBudget', unchecked: 'ifcUnchecked', unidentified: 'ifcUnidentified', known: 'ifcKnown', elsewhere: 'ifcElsewhere',
} as const satisfies Record<Refused, string>;

const LIST = 'max-h-72 space-y-2 overflow-y-auto';
const NOWHERE: OpenLandmark = { file: ['', ''], plan: ['', ''] };
const [IN_FILE, ON_PLAN] = ['file', 'plan'] as const;
const SIDES = [IN_FILE, ON_PLAN] as const;
type Marks = readonly [OpenLandmark, OpenLandmark];
const UNSET: Marks = [NOWHERE, NOWHERE];
const isSet = (mark: OpenLandmark): mark is Landmark => isPlace(mark.file) && isPlace(mark.plan);

/** What to call each room, by its key. Those with one name get a number, here and in the drawing. */
function numbered(rooms: readonly { key: string; name: string }[]): ReadonlyMap<string, string> {
  const names = new Map<string, string[]>();
  for (const { key, name } of rooms) names.set(name, [...names.get(name) ?? [], key]);
  return new Map([...names].flatMap(([name, keys]) => keys.map((key, i) => [key, keys.length > 1 ? `${name} (${i + 1})` : name])));
}

/** From the lowest storey to the highest. Those without a height come last. */
const upwards = (storeys: readonly Storey[]) => storeys.map((_, i) => i).sort((a, b) => (storeys[a].elevation ?? Infinity) - (storeys[b].elevation ?? Infinity) || a - b);

/** How many rooms come in, and for how many of those that are there something was taken. */
export const countOf = (all: Staged | null) => (all?.parts ?? []).reduce(({ rooms, takes }, { preview }) => ({
  rooms: rooms + (preview?.rooms.length ?? 0),
  takes: takes + (preview ? preview.changed.filter(({ took }) => took.name || took.outline).length + preview.missing.filter(({ took }) => took).length : 0),
}), { rooms: 0, takes: 0 });

/** `waits`: a new picture has no scale yet, so nobody can say where rooms lie on it. */
export function ChooseFile({ waits, onRead }: { waits: boolean; onRead: (work: FileWork) => void }) {
  const { t } = useTranslation('buildings');
  const [phase, setPhase] = useState<'idle' | 'reading' | Exclude<FileProblem, 'cancelled'>>('idle');
  const stop = useRef<AbortController>(undefined);
  useEffect(() => () => stop.current?.abort(), []);

  function cancel() {
    stop.current?.abort();
    setPhase('idle');
  }
  async function read(file: File) {
    const mine = new AbortController();
    stop.current = mine;
    setPhase('reading');
    const answer: FileAnswer | FileProblem = await readFile(file, mine.signal);
    if (mine.signal.aborted) return;
    if (typeof answer === 'string') return setPhase(answer === 'cancelled' ? 'idle' : answer);
    onRead({ name: file.name, answer, ...(answer.storeys.length === 1 ? { storey: 0, parts: { 0: { turn: 0 } } } : { storey: null, parts: {} }) });
  }

  return (
    <SectionPanel title={t('ifcTitle')} description={t('ifcHelp')}>
      <div className="space-y-3">
        <FilePicker accept=".ifc" disabled={waits || phase === 'reading'} onPick={(file) => void read(file)}><FileBox size={16} />{t('ifcChoose')}</FilePicker>
        {waits && <Notice>{t('scaleNeeded')}</Notice>}
        <div role="status">
          {phase === 'reading' ? (
            <div className="flex items-center gap-3 text-sm"><Spinner />{t('ifcReading')}
              <Button size="sm" variant="outline" onClick={cancel}>{t('common:cancel')}</Button></div>
          ) : phase !== 'idle' && <Notice>{t(PROBLEMS[phase])}</Notice>}
        </div>
      </div>
    </SectionPanel>
  );
}

/** The storeys that are taken, the ground floor first and then upwards, and the landmarks each is laid by. */
function landmarksOf({ answer: { storeys }, storey: ground, parts }: FileWork, outlines: readonly { outline: Point[] }[][], plan: PlanDocument) {
  if (ground === null) return { taken: [], marks: new Map<number, Marks>(), alone: false };
  const taken = [ground, ...upwards(storeys).filter((i) => i !== ground && parts[i])];
  // A plan with something in it has its own zero point. Without an outline there is nothing to lay on it.
  const begun = !isEmpty(plan);
  // Whatever is ticked, now or later, the zero point stays: rooms that were looked at do not move.
  const drawn = [ground, ...upwards(storeys).filter((i) => i !== ground && mayTake(storeys, ground, i))].find((i) => outlines[i].length > 0);
  const plain = begun && outlines[ground].length > 0 ? UNSET : plainLandmarks(drawn === undefined ? [] : outlines[drawn].map(({ outline }) => outline));
  const first = parts[ground]?.marks ?? plain;
  // A building has one zero point and one direction, so what is right for the ground floor is right for all its
  // storeys. A ground floor without outlines was laid on nothing: then every other storey needs its own.
  const alone = begun && outlines[ground].length === 0 && !parts[ground]?.marks;
  return { taken, alone, marks: new Map<number, Marks>(taken.map((i) => [i, i === ground ? first : parts[i].marks ?? (alone ? UNSET : first)])) };
}

export function ReviewFile({ plan, url, several, waiting, file, disabled, onChange, onStop, onApply }: {
  plan: PlanDocument;
  /** The picture of the floor that is looked at. */
  url: string | null;
  /** The server takes a plan with several floors. */
  several: boolean;
  /** The floors with a new picture that has no scale yet: nobody can say where rooms lie on it. */
  waiting: readonly string[];
  file: FileWork;
  disabled: boolean;
  onChange: (file: FileWork) => void;
  onStop: () => void;
  onApply: (all: Staged) => void;
}) {
  const { t } = useTranslation('buildings');
  const [question, others] = [useId(), useId()];
  const { answer: { storeys, spaces }, answer, storey: ground, parts } = file;
  const storey = file.at ?? ground;
  const part: StoreyWork = (storey !== null && parts[storey]) || { turn: 0 };
  const nameOf = (space: number) => spaces[space].name?.trim() || spaces[space].number?.trim() || t('ifcNameless');
  const storeyName = (i: number) => storeys[i].name?.trim() || t('ifcStoreyNumber', { number: i + 1 });
  const heights = ground === null ? storeys.map(({ elevation }) => elevation) : heightsFrom(storeys, ground);
  const up = upwards(storeys);
  const counts = useMemo(() => storeys.map((_, i) => spaces.filter((space) => space.storey === i).length), [storeys, spaces]);
  const outlines = useMemo(() => storeys.map((_, i) => spaces.flatMap(({ outline, storey }, n) => (outline && storey === i ? [{ key: String(n), outline }] : []))), [storeys, spaces]);
  const drawn = useMemo(() => (storey === null ? [] : outlines[storey]), [outlines, storey]);
  const over = useMemo(() => overlapping(drawn.map(({ outline }) => outline)), [drawn]);
  const laid = useMemo(() => landmarksOf(file, outlines, plan), [file, outlines, plan]);
  const all = useMemo(() => (ground === null ? null : staged(answer, ground, laid.taken.map((i) => {
    const [one, two] = laid.marks.get(i)!;
    return { storey: i, marks: isSet(one) && isSet(two) ? [one, two] as const : null, taken: parts[i]?.taken };
  }), plan, (order) => (order > 0 ? t('floorNumber', { number: order }) : t('basementNumber', { number: -order })))), [answer, ground, laid, parts, plan, t]);
  const shown = all?.parts.find((of) => of.storey === storey);
  const preview = shown?.preview ?? null;
  const marks: Marks = (storey !== null && laid.marks.get(storey)) || UNSET;
  const own = !isEmpty(plan) && drawn.length > 0;

  /** Landmarks of the ground floor count for the others too. What was taken was taken for rooms where they lay then. */
  const withPart = (change: Partial<StoreyWork>) => {
    const before = 'marks' in change && storey === ground ? Object.fromEntries(Object.entries(parts).map(([i, of]) => [i, { ...of, taken: undefined }])) : parts;
    onChange({ ...file, parts: { ...before, [storey!]: { ...part, ...('marks' in change && { taken: undefined }), ...change } } });
  };
  function mark(which: 0 | 1, side: typeof SIDES[number], place: OpenPlace, clicked = false) {
    const next = { ...marks[which], [side]: place };
    withPart({ marks: which === 0 ? [next, marks[1]] : [marks[0], next], turn: clicked && isSet(next) ? 1 : which });
  }
  const take = (was: Taken[string]['was'], took: Omit<Taken[string], 'was'>) => withPart({ taken: { ...part.taken, [was.key]: { ...took, was } } });
  function tick(i: number, on: boolean) {
    const { [i]: _, ...rest } = parts;
    onChange({ ...file, parts: on ? { ...parts, [i]: { turn: 0 } } : rest, at: on ? i : file.at === i ? undefined : file.at });
  }

  const [pointed, point] = useState<string>();
  const pointing = (key: string) => ({ onMouseEnter: () => point(key), onFocus: () => point(key), onMouseLeave: () => point(undefined), onBlur: () => point(undefined) });
  const floor = plan.floors.find(({ key }) => key === shown?.floor);
  const later = all?.plan.floors.find(({ key }) => key === shown?.floor);
  const there = floor?.rooms.filter(({ polygon }) => !polygon.some(isBlank)) ?? [];
  const called = useMemo(() => numbered(floor?.rooms ?? []), [floor]);
  const coming = preview?.rooms ?? [];
  const changed = preview?.changed ?? [];
  const dashed = [...coming.map(({ polygon }) => polygon), ...changed.flatMap(({ polygon }) => (polygon ? [polygon] : []))];
  const known = !!preview && preview.unchanged + changed.length + preview.missing.length + preview.unresolved.length > 0;
  const { rooms, takes } = countOf(all);
  const added = all?.parts.some(({ isNew }) => isNew);
  /** All storeys are taken together, so one that is not ready keeps the others back. */
  const back = all?.parts.find(({ preview, floor }) => !preview || waiting.includes(floor) || preview.changed.some(({ problem }) => problem));
  // A room over an earlier one has the same place for its name. The one that comes in is on top and gets it.
  const isUnder = (i: number) => over.has(i) && !coming.some(({ space }) => String(space) === drawn[i].key);
  const inFile = drawn.map(({ key, outline }, i) => ({ key, name: isUnder(i) ? '' : nameOf(Number(key)), polygon: outline })).sort((a, b) => Number(!!a.name) - Number(!!b.name));
  const beside = there.length > 0 || !later ? undefined : underOf(all!.plan.floors, later);
  const sheet = floor && hasPicture(floor) ? floor.backdrop : paper([...there.map(({ polygon }) => polygon), ...dashed, ...beside?.rings ?? []].flat());
  const fileSheet = useMemo(() => paper(drawn.flatMap(({ outline }) => outline), drawn[0]?.outline[0]), [drawn]);
  const pins = (side: typeof SIDES[number]) => marks.flatMap(({ [side]: place }, i) => (isPlace(place) ? [{ key: String(i), label: t('landmark', { number: i + 1 }), point: place as Point, chosen: part.turn === i }] : []));
  const marking = !!part.marks || (storey === ground ? own : laid.alone);
  const row = 'grid grid-cols-[5rem_minmax(0,1fr)_minmax(0,1fr)] items-center gap-2';
  const size = 'grid grid-cols-[minmax(0,1fr)] items-start gap-4';
  return (
    <SectionPanel title={t('ifcTitle')} description={t('ifcNothingYet', { name: file.name })} action={<Button size="sm" variant="outline" onClick={onStop}>{t('ifcStop')}</Button>}>
      <div className="space-y-6 text-sm">
        {storeys.length === 0 ? <Notice>{t('ifcNoStoreys')}</Notice> : (
          <div className="space-y-2">
            <h3 id={question} className="font-medium">{t('ifcStorey')}</h3>
            <RadioGroup aria-labelledby={question} className="max-h-72 overflow-y-auto" value={ground === null ? '' : String(ground)} onValueChange={(value) => onChange({ ...file, storey: Number(value), parts: { [Number(value)]: { turn: 0 as const } }, at: undefined })}>
              {up.map((i) => (
                <label key={i} className="flex items-center gap-2">
                  <RadioGroupItem value={String(i)} className="shrink-0" />
                  <span className="min-w-0 wrap-anywhere">{storeyName(i)}
                    <span className="block text-xs text-muted-foreground">{t('ifcRooms', { count: counts[i] })} · {i === ground ? t('groundFloor') : heights[i] === null ? t('ifcNoHeight')
                      : t(ground === null ? 'ifcHeightInFile' : 'ifcHeightFrom', { height: metresText(heights[i]) })}</span></span>
                </label>
              ))}
            </RadioGroup>
          </div>
        )}
        {several && ground !== null && storeys.length > 1 && (
          <div className="space-y-2">
            <h3 id={others} className="font-medium">{t('ifcMore')}</h3>
            <p className="text-xs text-muted-foreground">{t('ifcMoreHelp')}</p>
            <ul aria-labelledby={others} className={LIST}>
              {up.filter((i) => i !== ground).map((i) => {
                const [into, can] = [floorOf(answer, ground, i, plan), mayTake(storeys, ground, i)];
                return <li key={i}><CheckboxField label={storeyName(i)} checked={!!parts[i]} disabled={!parts[i] && (!can || into === 'split')} onChange={(on) => tick(i, on)}
                  hint={!can ? t('ifcNoFloor') : into === 'split' ? t('ifcSplit') : into ? t('ifcIntoFloor', { name: into.name }) : t('ifcNewFloor')} /></li>;
              })}
            </ul>
          </div>
        )}
        {laid.taken.length > 1 && (
          <div role="group" aria-label={t('ifcLook')} className="flex max-h-36 flex-wrap gap-2 overflow-y-auto">
            {laid.taken.map((i) => <ToggleButton key={i} pressed={i === storey} onClick={() => onChange({ ...file, at: i })} className={cn('rounded-md border border-border px-2 py-1.5 font-medium wrap-anywhere', i === storey && 'border-primary bg-primary/10')}>{storeyName(i)}</ToggleButton>)}
          </div>
        )}
        {storey !== null && (
          <>
            {marking ? <p className="text-muted-foreground">{t('landmarksHelp')}</p> : storey !== ground ? (
              <div className="flex flex-wrap items-center gap-3"><p className="min-w-0 grow basis-60 text-muted-foreground">{t('landmarksShared')}</p>
                <Button size="sm" variant="outline" onClick={() => withPart({ marks })}>{t('landmarksOwn')}</Button></div>
            ) : drawn.length > 0 && (
              <div className="flex flex-wrap items-center gap-3"><p className="min-w-0 grow basis-60 text-muted-foreground">{t('landmarksPlain')}</p>
                <Button size="sm" variant="outline" onClick={() => withPart({ marks })}>{t('landmarksSet')}</Button></div>
            )}
            {marking && (
              <div className={cn(size, 'sm:grid-cols-2')}>
                {([0, 1] as const).map((which) => (
                  <div key={which} role="group" aria-label={t('landmark', { number: which + 1 })} className="space-y-1.5">
                    <ToggleButton pressed={part.turn === which} onClick={() => withPart({ turn: which })} className={cn('w-full rounded-md border border-border px-2 py-1.5 text-start font-medium max-sm:justify-start', part.turn === which && 'border-primary bg-primary/10')}>
                      {t('landmark', { number: which + 1 })}
                    </ToggleButton>
                    <div className={cn(row, 'text-xs text-muted-foreground')} aria-hidden><span /><span>{t('right')}</span><span>{t('ahead')}</span></div>
                    {SIDES.map((side) => (
                      <div key={side} className={row}>
                        <span className="text-xs text-muted-foreground">{t(`landmark_${side}`)}</span>
                        <PlaceFields name={`${t('landmark', { number: which + 1 })}, ${t(`landmark_${side}`)}`} point={marks[which][side]} onChange={(place) => mark(which, side, place)} />
                      </div>
                    ))}
                  </div>
                ))}
              </div>
            )}
            <div className={cn(size, marking && 'lg:grid-cols-2')}>
              {marking && (
                <div className="space-y-2">
                  <h3 className="font-medium">{t('landmark_file')}</h3>
                  <PlanCanvas key={storey} label={t('landmark_file')} picture={{ url: null, ...fileSheet }} lie={lieOf({ backdrop: fileSheet })} rooms={inFile}
                    marks={pins(IN_FILE)} onPoint={(point) => mark(part.turn, IN_FILE, point, true)} />
                </div>
              )}
              {(marking || coming.length > 0 || known) && (
                <div className="space-y-2">
                  <h3 className="font-medium">{t('landmark_plan')}</h3>
                  {/* What is there already is what a landmark is set on. In a plan without rooms the new ones are drawn in full. */}
                  <PlanCanvas key={`${storey} ${sheet.widthPx} ${sheet.heightPx}`} label={t('landmark_plan')} picture={{ ...sheet, url }} lie={lieOf({ backdrop: sheet })} rooms={there.length > 0 ? there.map((room) => ({ ...room, name: called.get(room.key)! })) : coming} chosen={pointed} snap={there.length > 0}
                    under={there.length > 0 ? dashed : beside?.rings} marks={marking ? pins(ON_PLAN) : []} onPoint={(storey === ground ? own : marking) ? (point) => mark(part.turn, ON_PLAN, point, true) : undefined} lookKeys={t('ifcKeys')} />
                  {there.length > 0 ? dashed.length > 0 && <p className="text-xs text-muted-foreground">{t('ifcDashed')}</p> : beside && <p className="text-xs text-muted-foreground">{t('underlay', { name: beside.name })}</p>}
                </div>
              )}
            </div>
            {!preview ? <Notice role="status">{t(shown?.isSplit ? 'ifcSplit' : marks.every(isSet) ? 'landmarksClose' : 'landmarksMissing')}</Notice> : (
              <>
                {preview.misfit >= 0.01 && <Notice role="status">{t('landmarksMisfit', { distance: metresText(preview.misfit) })}</Notice>}
                {preview.foreign > 0 && <Notice role="status">{t('ifcForeign', { count: preview.foreign })}</Notice>}
                {preview.unclear && <Notice role="status">{t('ifcUnclear')}</Notice>}
                {preview.shifted && <Notice role="status">{t('ifcShifted')}</Notice>}
                <div className={cn(size, 'lg:grid-cols-2')}>
                  <div className="space-y-2">
                    <h3 role="status" className="font-medium">{coming.length > 0 ? t('ifcComing', { count: coming.length }) : t(known ? 'ifcNoNew' : 'ifcNone')}</h3>
                    {coming.length > 0 && <ul aria-label={t('ifcComing', { count: coming.length })} className="max-h-72 space-y-1 overflow-y-auto">{coming.map(({ key, name }) => <li key={key} className="wrap-anywhere">{name}</li>)}</ul>}
                  </div>
                  {preview.rejected.length > 0 && (
                    <div className="space-y-2">
                      <h3 className="font-medium">{t('ifcLeft', { count: preview.rejected.length })}</h3>
                      <ul aria-label={t('ifcLeft', { count: preview.rejected.length })} className={LIST}>
                        {preview.rejected.map(({ space, reason }) => <li key={space} className="wrap-anywhere">{nameOf(space)}<span className="block text-xs text-muted-foreground">{t(REASONS[reason])}</span></li>)}
                      </ul>
                    </div>
                  )}
                  {changed.length > 0 && (
                    <div className="space-y-2">
                      <h3 className="font-medium">{t('ifcChanged', { count: changed.length })}</h3>
                      <p className="text-xs text-muted-foreground">{t('ifcChangedHelp')}</p>
                      <ul aria-label={t('ifcChanged', { count: changed.length })} className={LIST}>
                        {changed.map(({ room, name, polygon, took, problem }) => (
                          <li key={room.key} {...pointing(room.key)}><div role="group" aria-label={called.get(room.key)} className="space-y-1 wrap-anywhere">{called.get(room.key)}
                            {name !== undefined && <CheckboxField label={t('ifcTakeName', { name })} checked={!!took.name} onChange={(on) => take(room, { ...took, name: on })} />}
                            {polygon && <CheckboxField label={t('ifcTakeOutline')} checked={!!took.outline} onChange={(on) => take(room, { ...took, outline: on })} />}
                            {problem && <span role="alert" className="block text-xs text-destructive">{t(REASONS[problem])}</span>}
                          </div></li>
                        ))}
                      </ul>
                    </div>
                  )}
                  {preview.missing.length > 0 && (
                    <div className="space-y-2">
                      <h3 className="font-medium">{t('ifcMissing', { count: preview.missing.length })}</h3>
                      <p className="text-xs text-muted-foreground">{t(preview.unsure ? 'ifcUnsure' : 'ifcMissingHelp')}</p>
                      <ul aria-label={t('ifcMissing', { count: preview.missing.length })} className={LIST}>
                        {preview.missing.map(({ room, took }) => <li key={room.key} {...pointing(room.key)} className="wrap-anywhere">{preview.unsure ? called.get(room.key)
                          : <CheckboxField label={t('ifcRemove', { name: called.get(room.key) })} checked={took} onChange={(on) => take(room, { gone: on })} />}</li>)}
                      </ul>
                    </div>
                  )}
                  {preview.unresolved.length > 0 && (
                    <div className="space-y-2">
                      <h3 className="font-medium">{t('ifcUnresolved', { count: preview.unresolved.length })}</h3>
                      <ul aria-label={t('ifcUnresolved', { count: preview.unresolved.length })} className={LIST}>
                        {preview.unresolved.map(({ room, reason }) => <li key={room.key} {...pointing(room.key)} className="wrap-anywhere">{called.get(room.key)}<span className="block text-xs text-muted-foreground">{t(REASONS[reason])}</span></li>)}
                      </ul>
                    </div>
                  )}
                </div>
                {preview.unchanged > 0 && <p className="text-muted-foreground">{t('ifcUnchanged', { count: preview.unchanged })}</p>}
                {coming.length > 0 && preview.height !== null && <p className="text-muted-foreground">{t('ifcHeight', { height: metresText(later!.height) })}</p>}
                {shown!.isNew && <p className="text-muted-foreground">{t('ifcFloorAt', { elevation: metresText(later!.z), height: metresText(later!.height) })}</p>}
              </>
            )}
            {all?.problem && <Notice role="status">{all.problem.over ? t('floorOverlaps', { name: all.problem.floor.name, below: all.problem.over.name }) : t('blockedFloorNamed', { name: all.problem.floor.name })}</Notice>}
            {all?.over && <Notice role="status">{t(`ifcOver_${all.over}`)}</Notice>}
            {shown && waiting.includes(shown.floor) && <Notice role="status">{t('scaleNeeded')}</Notice>}
            {back && back.storey !== storey && <Notice role="status">{t('ifcNotReady', { name: storeyName(back.storey) })}</Notice>}
            {all && (preview || laid.taken.length > 1) && <Button disabled={disabled || (rooms + takes === 0 && !added) || !!back || !!all.problem || !!all.over} onClick={() => onApply(all)}>{takes > 0 || (added && rooms === 0) ? t('ifcApply') : t('ifcAdd', { count: rooms })}</Button>}
          </>
        )}
      </div>
    </SectionPanel>
  );
}
