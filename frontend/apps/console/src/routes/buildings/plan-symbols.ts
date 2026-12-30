// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Where the symbols of equipment go on the flat plan. Each stands on its footprint. Where a device marker
// or another symbol is in the way it is smaller, or right beside with a line to it; the chosen one and those with a fault or
// an alarm choose first. One that finds no room is its footprint alone, and the list has it as always.
import i18n from 'i18next';
import type { LabelRect, Size } from '../../../../../packages/widgets/src/image-layout';
import type { Metres3 } from './equipment';
import type { LiveEquipment, LivePiece, LivePipe } from './live-equipment';
import { readingText } from './plan-device';
import { holds } from './rings';
import type { Point } from './transform';

/** From this size on a symbol can be told from the others. */
export const ART = 36;
const MOST = 88;
/** A sign for the state and nothing else, as in the list. */
const SIGN = 24;
/** The same where they stand side by side. Too small to be hit: the drawing takes the click. */
export const TINY = 16;
/** Half a device marker and a little air. */
const ASIDE = 16;
const AROUND: Point[] = [[1, 0], [-1, 0], [0, -1], [0, 1], [1, -1], [-1, -1], [1, 1], [-1, 1]];
/** Further away, for what matters most. */
const FURTHER = [2, 3].flatMap((times) => AROUND.map(([right, down]): Point => [right * times, down * times]));

const SQUARE = 48;
/** No symbol reaches further from its place than this. */
const FARTHEST = 3 * (SIGN / 2 + ASIDE) + SIGN / 2;

export type PlacedEquipment = LiveEquipment & { base: Metres3 };
export const hasPlace = (body: LiveEquipment): body is PlacedEquipment => body.base !== null;

/** On the screen. */
export interface DrawnEquipment {
  body: PlacedEquipment;
  ring: Point[];
  /** The room it stands in. */
  room: readonly Point[];
  middle: Point;
  /** Its shorter side. */
  side: number;
}

/** The middle of a symbol and its size. */
export interface Spot {
  left: number;
  top: number;
  size: number;
}

/** What matters most is 0: the chosen one, then a fault or an alarm. */
export const weight = ({ key, state, alarms }: LivePiece, chosen: string | undefined) => (key === chosen ? 0 : state === 'fault' || alarms.length > 0 ? 1 : 2);

export function boundsOf(ring: readonly Point[]): LabelRect {
  const [xs, ys] = [ring.map(([x]) => x), ring.map(([, y]) => y)];
  const [left, top] = [Math.min(...xs), Math.min(...ys)];
  return { left, top, width: Math.max(...xs) - left, height: Math.max(...ys) - top };
}

const apart = (a: LabelRect, b: LabelRect) => a.left + a.width <= b.left || b.left + b.width <= a.left || a.top + a.height <= b.top || b.top + b.height <= a.top;
export const covers = (spot: Spot | undefined, x: number, y: number) => !!spot && Math.max(Math.abs(x - spot.left), Math.abs(y - spot.top)) <= spot.size / 2;
const rectOf = ({ left, top, size }: Spot): LabelRect => ({ left: left - size / 2, top: top - size / 2, width: size, height: size });

/** Rectangles by the squares they touch: whether a place is free is asked of those close by and not of all. */
function gridOf(rects: readonly LabelRect[]) {
  const squares = new Map<number, LabelRect[]>();
  const touched = ({ left, top, width, height }: LabelRect) => {
    const [first, last, from, to] = [left, left + width, top, top + height].map((at) => Math.floor(at / SQUARE));
    const keys: number[] = [];
    for (let x = first; x <= last; x++) for (let y = from; y <= to; y++) keys.push(x * 1e6 + y);
    return keys;
  };
  const add = (rect: LabelRect) => touched(rect).forEach((key) => { const there = squares.get(key); if (there) there.push(rect); else squares.set(key, [rect]); });
  rects.forEach(add);
  return { add, isFree: (rect: LabelRect) => touched(rect).every((key) => (squares.get(key) ?? []).every((other) => apart(rect, other))) };
}

/** By key. Adds what it places to `taken`. */
export function placeSymbols(drawn: readonly DrawnEquipment[], pins: readonly LabelRect[], taken: LabelRect[], box: Size, chosen: string | undefined): ReadonlyMap<string, Spot> {
  const spots = new Map<string, Spot>();
  const [markers, obstacles] = [gridOf(pins), gridOf(taken)];
  const bounds = drawn.map(({ body, ring, middle: [left, top] }) => ({ body, rect: boundsOf(ring), sign: rectOf({ left, top, size: TINY }) }));
  const within = ({ left, top, width, height }: LabelRect) => left >= 0 && top >= 0 && left + width <= box.width && top + height <= box.height;
  for (const { body, room, middle: [x, y], side } of [...drawn].sort((a, b) => weight(a.body, chosen) - weight(b.body, chosen))) {
    const urgent = weight(body, chosen) < 2;
    // Whatever is further away is not in the way.
    const around = rectOf({ left: x, top: y, size: 2 * FARTHEST });
    const others = bounds.filter((other) => other.body !== body && !(apart(around, other.rect) && apart(around, other.sign)));
    const at = (size: number, [right, down]: Point = [0, 0]): Spot => ({ left: x + right * (size / 2 + ASIDE), top: y + down * (size / 2 + ASIDE), size });
    const free = (spot: Spot, of: readonly LabelRect[]) => {
      const rect = rectOf(spot);
      return within(rect) && obstacles.isFree(rect) && of.every((other) => apart(rect, other));
    };
    // It leaves its neighbours the room for a sign, unless it matters more.
    const signs = urgent ? [] : others.map(({ sign }) => sign);
    const on = (size: number) => (free(at(size), signs) ? at(size) : undefined);
    // Beside its place only to stay clear of a marker or because it matters: never over a neighbour or in another room.
    const moves = urgent || !markers.isFree(rectOf(at(SIGN)));
    const outlines = moves ? others.map(({ rect }) => rect) : [];
    const by = (size: number, ways = AROUND) => (moves ? ways.map((way) => at(size, way)).find((spot) => holds(room, [spot.left, spot.top]) && free(spot, outlines)) : undefined);
    const spot = on(Math.max(ART, Math.min(MOST, side * 0.85))) ?? on(ART) ?? by(ART) ?? on(SIGN) ?? by(SIGN) ?? on(TINY) ?? (urgent ? by(SIGN, FURTHER) ?? at(SIGN) : undefined);
    if (!spot) continue;
    spots.set(body.key, spot);
    taken.push(rectOf(spot));
    obstacles.add(rectOf(spot));
  }
  return spots;
}

/** On the screen. */
export interface DrawnPipe {
  pipe: LivePipe;
  way: Point[];
  /** As wide as it is, but never too thin to be seen. */
  width: number;
}

/** The straight pieces of a way, the longest first. `turn` is where they go, in degrees. One that goes straight up or down is left out. */
export const piecesOn = (way: readonly Point[]) => way.slice(1).map((to, i) => ({ from: way[i], to, long: Math.hypot(to[0] - way[i][0], to[1] - way[i][1]), turn: (Math.atan2(to[1] - way[i][1], to[0] - way[i][0]) * 180) / Math.PI }))
  .filter(({ long }) => long > 0).sort((a, b) => b.long - a.long);

/** `turn`: which way it flows there. `to`: the place on the pipe it stands beside, when it is not on it. */
export type Sign = Spot & { turn: number; to?: Point };

/** Where the sign of each pipe goes, on the pipe and beside everything else. Adds what it places to `taken`. */
export function placeSigns(drawn: readonly DrawnPipe[], bodies: readonly LabelRect[], taken: LabelRect[], box: Size, chosen: string | undefined): ReadonlyMap<string, Sign> {
  const signs = new Map<string, Sign>();
  for (const { pipe, way } of [...drawn].sort((a, b) => weight(a.pipe, chosen) - weight(b.pipe, chosen))) {
    const urgent = weight(pipe, chosen) < 2;
    const places = piecesOn(way).flatMap(({ from, to, turn }) => [0.5, 0.3, 0.7, 0.15, 0.85].map((part) => ({ left: from[0] + (to[0] - from[0]) * part, top: from[1] + (to[1] - from[1]) * part, turn: pipe.flow === 'reverse' ? turn + 180 : turn })));
    const spots: Sign[] = (urgent ? [SIGN, TINY] : [TINY]).flatMap((size) => places.map((place) => ({ ...place, size })));
    const free = (of: readonly Sign[], others: readonly LabelRect[]) => of.find((one) => {
      const rect = rectOf(one);
      return rect.left >= 0 && rect.top >= 0 && rect.left + rect.width <= box.width && rect.top + rect.height <= box.height && others.every((other) => apart(rect, other));
    });
    // One that matters may lie on an outline, or beside the pipe with a line to it.
    const beside = urgent ? places.flatMap((place) => [...AROUND, ...FURTHER].map(([right, down]) => ({ ...place, left: place.left + right * (SIGN / 2 + ASIDE), top: place.top + down * (SIGN / 2 + ASIDE), size: SIGN, to: [place.left, place.top] as Point }))) : [];
    const spot = free(spots, [...taken, ...bodies]) ?? (urgent ? free(spots, taken) ?? free(beside, taken) ?? spots[0] : undefined);
    if (!spot) continue;
    signs.set(pipe.key, spot);
    taken.push(rectOf(spot));
  }
  return signs;
}

/** How wide a text is about. Chinese characters are as wide as they are high. */
export const labelWidth = (text: string) => Math.min(168, [...text].reduce((width, sign) => width + (sign > '\u2e7f' ? 12.5 : 7.5), 26));

/** The text beside a symbol, and a shorter one for where that has no room. The level of a tank or what flows comes first. */
export function tagTexts(piece: LivePiece): string[] {
  const { label } = piece;
  if (piece.kind === 'pipe') return piece.reading && !piece.gap ? [`${readingText(piece.reading)} · ${label}`, readingText(piece.reading)] : [label];
  const { fill } = piece;
  if (fill === undefined) return [label];
  const level = new Intl.NumberFormat(i18n.resolvedLanguage ?? 'en', { style: 'percent' }).format(Math.round(fill * 100) / 100);
  return [`${level} · ${label}`, level];
}
