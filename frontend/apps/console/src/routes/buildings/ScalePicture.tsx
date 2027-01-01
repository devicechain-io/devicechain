// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Gives a picture its scale: the plan's zero point, a second point, and the true distance between them.
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { FormField } from '@/components/ui/form-field';
import { NumberField } from '@/components/ui/number-field';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { Notice } from '@/components/ui/notice';
import { ToggleButton } from '@/components/ui/toggle-button';
import { cn } from '@/lib/utils';
import '@/i18n/lazy/buildings';
import type { ShownFloorPicture } from './PlanParts';
import { PlanCanvas } from './PlanCanvas';
import { PlaceFields, isPlace, type OpenPlace } from './PointFields';
import { metresText } from './plan-device';
import type { ScaleWork } from './plan-document';
import type { TracedRoom, Under } from './RoomTracer';
import type { Ring } from './rings';
import { asPixels, calibrated, toMetres, toPixels, type Backdrop, type Point } from './transform';

const NOWHERE: OpenPlace = ['', ''];
const NAMES = ['zeroPoint', 'secondPoint'] as const;
const ANY_STEP = 'any';

export function ScalePicture({ picture, now, rooms, under, begun, onBegin, onScale }: {
  picture: ShownFloorPicture;
  /** How the picture lies already, when it does. */
  now: Backdrop | null;
  rooms: readonly TracedRoom[];
  under?: Under;
  /** What was marked and typed before, on this floor. */
  begun?: ScaleWork;
  onBegin: (begun: ScaleWork) => void;
  onScale: (lie: Backdrop) => void;
}) {
  const { t } = useTranslation('buildings');
  const paper = asPixels(picture.heightPx);
  const work: ScaleWork = begun ?? { points: [now ? toMetres(paper, [now.originX, now.originY]) : NOWHERE, NOWHERE], turn: now ? 1 : 0, distance: '', direction: '' };
  const { points, turn, distance, direction } = work;
  const change = (next: Partial<ScaleWork>) => onBegin({ ...work, ...next });
  const numbers = useNumberValidity();
  const withPoint = (which: 0 | 1, to: OpenPlace): ScaleWork['points'] => (which === 0 ? [to, points[1]] : [points[0], to]);

  const [zero, second] = points;
  const on = (place: OpenPlace): Point | null => {
    if (!isPlace(place)) return null;
    const [x, y] = toPixels(paper, place);
    return x >= 0 && y >= 0 && x <= picture.widthPx && y <= picture.heightPx ? [x, y] : null;
  };
  const [from, to] = [on(zero), on(second)];
  const outside = [zero, second].some((place) => isPlace(place) && !on(place));
  const apart = from && to && Math.hypot(from[0] - to[0], from[1] - to[1]) >= 1;
  const next = apart && Number(distance) > 0 ? calibrated(from, to, Number(distance), direction === '' ? undefined : Number(direction)) : null;
  const lie = next ?? now;
  const onPaper = (ring: Ring) => (lie ? ring.map((corner) => toMetres(paper, toPixels(lie, corner))) : []);
  return (
    <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <PlanCanvas
        label={t('scaleDrawing')}
        picture={picture}
        lie={paper}
        metric={false}
        snap={false}
        rooms={lie ? rooms.map((room) => ({ ...room, polygon: onPaper(room.polygon) })) : []}
        under={lie && under ? under.rings.map(onPaper) : undefined}
        marks={points.flatMap((point, i) => (isPlace(point) ? [{ key: NAMES[i], label: t(NAMES[i]), point, chosen: turn === i }] : []))}
        onPoint={(point) => change({ points: withPoint(turn, point), turn: 1 })}
      />
      <div className="space-y-4 text-sm">
        <p className="text-muted-foreground">{t('scaleHelp')}</p>
        {under && <Notice>{t('sameZero', { name: under.name })}{lie && ` ${t('underlay', { name: under.name })}`}</Notice>}
        {NAMES.map((name, i) => (
          <div key={name} className="space-y-1.5" role="group" aria-label={t(name)}>
            <ToggleButton pressed={turn === i} onClick={() => change({ turn: i as 0 | 1 })} className={cn('w-full rounded-md border border-border px-2 py-1.5 text-start font-medium max-sm:justify-start', turn === i && 'border-primary bg-primary/10')}>
              {t(name)}
            </ToggleButton>
            <div className="grid grid-cols-2 gap-2"><PlaceFields name={t(name)} point={points[i]} pixels onChange={(place) => change({ points: withPoint(i as 0 | 1, place) })} />
              <span className="text-xs text-muted-foreground">{t('fromLeft')}</span><span className="text-xs text-muted-foreground">{t('fromBottom')}</span></div>
          </div>
        ))}
        {outside && <Notice role="status">{t('pointOutside')}</Notice>}
        <NumberValidityScope validity={numbers}>
          <FormField label={t('distance')} htmlFor="scale-distance">
            <NumberField id="scale-distance" value={distance} min={0} step={ANY_STEP} onValueChange={(text) => change({ distance: text })} />
          </FormField>
          <FormField label={t('direction')} htmlFor="scale-direction" description={t('directionHelp')}>
            <NumberField id="scale-direction" value={direction} min={0} max={360} step={ANY_STEP} onValueChange={(text) => change({ direction: text })} />
          </FormField>
        </NumberValidityScope>
        {lie && <p role="status">{t(next ? 'sizeNext' : 'sizeNow', { width: metresText(round(picture.widthPx * lie.metresPerPixel)), height: metresText(round(picture.heightPx * lie.metresPerPixel)) })}</p>}
        {rooms.length > 0 && <Notice>{t('roomsStay', { count: rooms.length })}</Notice>}
        <Button disabled={!next || numbers.unreadable} onClick={() => next && onScale(next)}>{t('useScale')}</Button>
      </div>
    </div>
  );
}

const round = (metres: number) => Math.round(metres * 10) / 10;
