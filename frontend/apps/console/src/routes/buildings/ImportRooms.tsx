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
import { groundOf } from './floor-selection';
import type { Taken } from './ifc/compare';
import { heightsFrom, isEmpty, paper, plainLandmarks, previewOf, type Landmark, type Preview, type Refused } from './ifc/preview';
import { overlapping } from './ifc/overlapping';
import { readFile, type FileAnswer, type FileProblem } from './ifc/read-file';
import { metresText } from './plan-device';
import { hasPicture, lieOf, type FileWork, type OpenLandmark, type PlanDocument } from './plan-document';
import type { ShownFloorPicture } from './PlanParts';
import { PlanCanvas } from './PlanCanvas';
import { PlaceFields, isPlace, type OpenPlace } from './PointFields';
import type { Under } from './RoomTracer';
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
const isSet = (mark: OpenLandmark): mark is Landmark => isPlace(mark.file) && isPlace(mark.plan);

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
    onRead({ name: file.name, answer, storey: answer.storeys.length === 1 ? 0 : null, turn: 0 });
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

export function ReviewFile({ plan, picture, under, file, disabled, onChange, onStop, onApply }: {
  plan: PlanDocument;
  /** The picture of the ground floor. */
  picture: ShownFloorPicture;
  under?: Under;
  file: FileWork;
  disabled: boolean;
  onChange: (file: FileWork) => void;
  onStop: () => void;
  onApply: (preview: Preview) => void;
}) {
  const { t } = useTranslation('buildings');
  const question = useId();
  const { answer: { storeys, spaces }, answer, storey } = file;
  const nameOf = (space: number) => spaces[space].name?.trim() || spaces[space].number?.trim() || t('ifcNameless');
  const heights = storey === null ? storeys.map(({ elevation }) => elevation) : heightsFrom(storeys, storey);
  const upwards = storeys.map((_, i) => i).sort((a, b) => (storeys[a].elevation ?? Infinity) - (storeys[b].elevation ?? Infinity) || a - b);
  const counts = useMemo(() => storeys.map((_, i) => spaces.filter((space) => space.storey === i).length), [storeys, spaces]);
  const drawn = useMemo(() => spaces.flatMap(({ outline, ...space }, i) => (outline && space.storey === storey ? [{ key: String(i), outline }] : [])), [spaces, storey]);
  const over = useMemo(() => overlapping(drawn.map(({ outline }) => outline)), [drawn]);
  const plain = useMemo(() => plainLandmarks(drawn.map(({ outline }) => outline)), [drawn]);

  // A plan with something in it has its own zero point. Without an outline there is nothing to lay on it.
  const own = !isEmpty(plan) && drawn.length > 0;
  const marks = file.marks ?? (own ? [NOWHERE, NOWHERE] as const : plain);
  const preview = useMemo(() => {
    const [one, two] = marks;
    return storey !== null && isSet(one) && isSet(two) ? previewOf(answer, storey, [one, two], plan, file.taken) : null;
  }, [answer, storey, marks, plan, file.taken]);
  function mark(which: 0 | 1, side: typeof SIDES[number], place: OpenPlace, clicked = false) {
    const next = { ...marks[which], [side]: place };
    onChange({ ...file, marks: which === 0 ? [next, marks[1]] : [marks[0], next], turn: clicked && isSet(next) ? 1 : which, taken: undefined });
  }
  const take = (was: Taken[string]['was'], took: Omit<Taken[string], 'was'>) => onChange({ ...file, taken: { ...file.taken, [was.key]: { ...took, was } } });

  const floor = groundOf(plan.floors);
  const there = floor.rooms.filter(({ polygon }) => !polygon.some(isBlank));
  const coming = preview?.rooms ?? [];
  const changed = preview?.changed ?? [];
  const dashed = [...coming.map(({ polygon }) => polygon), ...changed.flatMap(({ polygon }) => (polygon ? [polygon] : []))];
  const known = !!preview && preview.unchanged + changed.length + preview.missing.length + preview.unresolved.length > 0;
  const takes = changed.filter(({ took }) => took.name || took.outline).length + (preview?.missing.filter(({ took }) => took).length ?? 0);
  // A room over an earlier one has the same place for its name. The one that comes in is on top and gets it.
  const isUnder = (i: number) => over.has(i) && !coming.some(({ space }) => String(space) === drawn[i].key);
  const inFile = drawn.map(({ key, outline }, i) => ({ key, name: isUnder(i) ? '' : nameOf(Number(key)), polygon: outline })).sort((a, b) => Number(!!a.name) - Number(!!b.name));
  const beside = there.length > 0 ? undefined : under;
  const sheet = hasPicture(floor) ? floor.backdrop : paper([...there.map(({ polygon }) => polygon), ...dashed, ...beside?.rings ?? []].flat());
  const fileSheet = useMemo(() => paper(drawn.flatMap(({ outline }) => outline), drawn[0]?.outline[0]), [drawn]);
  const pins = (side: typeof SIDES[number]) => marks.flatMap(({ [side]: place }, i) => (isPlace(place) ? [{ key: String(i), label: t('landmark', { number: i + 1 }), point: place as Point, chosen: file.turn === i }] : []));
  const marking = own || !!file.marks;
  const row = 'grid grid-cols-[5rem_minmax(0,1fr)_minmax(0,1fr)] items-center gap-2';
  const size = 'grid grid-cols-[minmax(0,1fr)] items-start gap-4';
  return (
    <SectionPanel title={t('ifcTitle')} description={t('ifcNothingYet', { name: file.name })} action={<Button size="sm" variant="outline" onClick={onStop}>{t('ifcStop')}</Button>}>
      <div className="space-y-6 text-sm">
        {storeys.length === 0 ? <Notice>{t('ifcNoStoreys')}</Notice> : (
          <div className="space-y-2">
            <h3 id={question} className="font-medium">{t('ifcStorey')}</h3>
            <RadioGroup aria-labelledby={question} className="max-h-72 overflow-y-auto" value={storey === null ? '' : String(storey)} onValueChange={(value) => onChange({ ...file, storey: Number(value), marks: undefined, turn: 0, taken: undefined })}>
              {upwards.map((i) => (
                <label key={i} className="flex items-center gap-2">
                  <RadioGroupItem value={String(i)} className="shrink-0" />
                  <span className="min-w-0 wrap-anywhere">{storeys[i].name?.trim() || t('ifcStoreyNumber', { number: i + 1 })}
                    <span className="block text-xs text-muted-foreground">{t('ifcRooms', { count: counts[i] })} · {i === storey ? t('groundFloor') : heights[i] === null ? t('ifcNoHeight')
                      : t(storey === null ? 'ifcHeightInFile' : 'ifcHeightFrom', { height: metresText(heights[i]) })}</span></span>
                </label>
              ))}
            </RadioGroup>
          </div>
        )}
        {storey !== null && (
          <>
            {marking ? <p className="text-muted-foreground">{t('landmarksHelp')}</p> : drawn.length > 0 && (
              <div className="flex flex-wrap items-center gap-3"><p className="min-w-0 grow basis-60 text-muted-foreground">{t('landmarksPlain')}</p>
                <Button size="sm" variant="outline" onClick={() => onChange({ ...file, marks: plain, taken: undefined })}>{t('landmarksSet')}</Button></div>
            )}
            {marking && (
              <div className={cn(size, 'sm:grid-cols-2')}>
                {([0, 1] as const).map((which) => (
                  <div key={which} role="group" aria-label={t('landmark', { number: which + 1 })} className="space-y-1.5">
                    <ToggleButton pressed={file.turn === which} onClick={() => onChange({ ...file, turn: which })} className={cn('w-full rounded-md border border-border px-2 py-1.5 text-start font-medium max-sm:justify-start', file.turn === which && 'border-primary bg-primary/10')}>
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
                    marks={pins(IN_FILE)} onPoint={(point) => mark(file.turn, IN_FILE, point, true)} />
                </div>
              )}
              {(marking || coming.length > 0) && (
                <div className="space-y-2">
                  <h3 className="font-medium">{t('landmark_plan')}</h3>
                  {/* What is there already is what a landmark is set on. In a plan without rooms the new ones are drawn in full. */}
                  <PlanCanvas key={`${sheet.widthPx} ${sheet.heightPx}`} label={t('landmark_plan')} picture={{ ...sheet, url: picture.url }} lie={lieOf({ backdrop: sheet })} rooms={there.length > 0 ? there : coming} snap={there.length > 0}
                    under={there.length > 0 ? dashed : beside?.rings} marks={marking ? pins(ON_PLAN) : []} onPoint={own ? (point) => mark(file.turn, ON_PLAN, point, true) : undefined} lookKeys={t('ifcKeys')} />
                  {there.length > 0 ? dashed.length > 0 && <p className="text-xs text-muted-foreground">{t('ifcDashed')}</p> : beside && <p className="text-xs text-muted-foreground">{t('underlay', { name: beside.name })}</p>}
                </div>
              )}
            </div>
            {!preview ? <Notice role="status">{t(marks.every(isSet) ? 'landmarksClose' : 'landmarksMissing')}</Notice> : (
              <>
                {preview.misfit >= 0.01 && <Notice role="status">{t('landmarksMisfit', { distance: metresText(preview.misfit) })}</Notice>}
                {preview.foreign > 0 && <Notice role="status">{t('ifcForeign', { count: preview.foreign })}</Notice>}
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
                          <li key={room.key}><div role="group" aria-label={room.name} className="space-y-1 wrap-anywhere">{room.name}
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
                      <p className="text-xs text-muted-foreground">{t('ifcMissingHelp')}</p>
                      <ul aria-label={t('ifcMissing', { count: preview.missing.length })} className={LIST}>
                        {preview.missing.map(({ room, took }) => <li key={room.key}><CheckboxField label={t('ifcRemove', { name: room.name })} checked={took} onChange={(on) => take(room, { gone: on })} /></li>)}
                      </ul>
                    </div>
                  )}
                  {preview.unresolved.length > 0 && (
                    <div className="space-y-2">
                      <h3 className="font-medium">{t('ifcUnresolved', { count: preview.unresolved.length })}</h3>
                      <ul aria-label={t('ifcUnresolved', { count: preview.unresolved.length })} className={LIST}>
                        {preview.unresolved.map(({ room, reason }) => <li key={room.key} className="wrap-anywhere">{room.name}<span className="block text-xs text-muted-foreground">{t(REASONS[reason])}</span></li>)}
                      </ul>
                    </div>
                  )}
                </div>
                {preview.unchanged > 0 && <p className="text-muted-foreground">{t('ifcUnchanged', { count: preview.unchanged })}</p>}
                {coming.length > 0 && preview.height !== null && <p className="text-muted-foreground">{t('ifcHeight', { height: metresText(preview.height) })}</p>}
                <Button disabled={disabled || coming.length + takes === 0 || changed.some(({ problem }) => problem)} onClick={() => onApply(preview)}>{takes > 0 ? t('ifcApply') : t('ifcAdd', { count: coming.length })}</Button>
              </>
            )}
          </>
        )}
      </div>
    </SectionPanel>
  );
}
