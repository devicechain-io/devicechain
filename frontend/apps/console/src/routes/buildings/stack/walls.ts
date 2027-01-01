// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The walls of a floor. Nobody draws them: they are the edges of the rooms, each once, however many
// rooms share it and however little of it they share.
import type { Point } from '../transform';

export interface Wall {
  from: Point;
  to: Point;
  /** With a room on one side only: on the left, looking from `from` to `to`. */
  outer: boolean;
}

type Span = [number, number];

/** Corners are kept to the millimetre, so a corner "on" a slanted wall may lie this far beside it. */
const BESIDE = 0.003;
const SHORTEST = 0.005;
/** The side of a square in the index of walls. */
const CELL = 2;
/** So many squares along one wall at most: a drawing in the wrong scale can be kilometres wide. */
const MOST_CELLS = 2000;

interface Line {
  from: Point;
  /** Unit vector along the wall. */
  way: Point;
  length: number;
  shared: Span[];
}

const along = ({ from, way }: Line, [x, y]: Point) => (x - from[0]) * way[0] + (y - from[1]) * way[1];
const beside = ({ from, way }: Line, [x, y]: Point) => Math.abs((x - from[0]) * way[1] - (y - from[1]) * way[0]);
const at = ({ from, way }: Line, distance: number): Point => [from[0] + way[0] * distance, from[1] + way[1] * distance];

function lineOf(from: Point, to: Point): Line {
  const length = Math.hypot(to[0] - from[0], to[1] - from[1]);
  return { from, way: [(to[0] - from[0]) / length, (to[1] - from[1]) / length], length, shared: [] };
}

/** What of 0 … length is in none of the spans. */
function gaps(length: number, spans: Span[]): Span[] {
  const free: Span[] = [];
  let reached = 0;
  for (const [a, b] of [...spans].sort((one, two) => one[0] - two[0])) {
    if (a - reached > SHORTEST) free.push([reached, a]);
    reached = Math.max(reached, b);
  }
  if (length - reached > SHORTEST) free.push([reached, length]);
  return free;
}

/**
 * Each edge, the longest first, becomes a wall where no wall stands yet. An edge that overlaps a longer
 * one always has an end on it, so looking around its two ends finds every such wall.
 */
export function wallsOf(rooms: readonly { polygon: readonly { x: number; y: number }[] }[]): Wall[] {
  const edges = rooms.flatMap(({ polygon }) => {
    const sides = polygon.map((p, i) => [p, polygon[(i + 1) % polygon.length]] as const);
    const clockwise = sides.reduce((sum, [p, q]) => sum + p.x * q.y - q.x * p.y, 0) < 0;
    return sides.map(([p, q]): Line => (clockwise ? lineOf([q.x, q.y], [p.x, p.y]) : lineOf([p.x, p.y], [q.x, q.y])));
  }).filter(({ length }) => length > 0).sort((a, b) => b.length - a.length);

  const standing: Line[] = [];
  const cells = new Map<number, Line[]>();
  const size = Math.max(CELL, (edges[0]?.length ?? 0) / MOST_CELLS);
  const cell = (x: number, y: number) => Math.floor(x / size) * 2 ** 24 + Math.floor(y / size);
  const stand = (line: Line) => {
    standing.push(line);
    const steps = Math.ceil((2 * line.length) / size);
    for (let i = 0; i <= steps; i++) {
      const key = cell(...at(line, (line.length * i) / steps));
      const here = cells.get(key);
      if (!here) cells.set(key, [line]);
      else if (here[here.length - 1] !== line) here.push(line);
    }
  };
  /** Adds the walls whose line runs through this point. */
  const near = (point: Point, found: Set<Line>) => {
    for (let dx = -1; dx <= 1; dx++) for (let dy = -1; dy <= 1; dy++) {
      for (const line of cells.get(cell(point[0] + dx * size, point[1] + dy * size)) ?? []) if (beside(line, point) <= 2 * BESIDE) found.add(line);
    }
  };

  for (const edge of edges) {
    const ends = [edge.from, at(edge, edge.length)] as const;
    const covered: Span[] = [];
    const found = new Set<Line>();
    for (const end of ends) near(end, found);
    for (const wall of found) {
      const [a, b] = ends.map((end) => along(wall, end)).sort((one, two) => one - two);
      const span: Span = [Math.max(0, a), Math.min(wall.length, b)];
      if (span[1] - span[0] <= SHORTEST || span.some((distance) => beside(edge, at(wall, distance)) > BESIDE)) continue;
      wall.shared.push(span);
      covered.push(span.map((distance) => along(edge, at(wall, distance))).sort((one, two) => one - two) as Span);
    }
    for (const [a, b] of gaps(edge.length, covered)) stand(lineOf(at(edge, a), at(edge, b)));
  }

  return standing.flatMap((line) => {
    const outer = gaps(line.length, line.shared);
    const shared = gaps(line.length, outer);
    const piece = (isOuter: boolean) => ([a, b]: Span): Wall => ({ from: at(line, a), to: at(line, b), outer: isOuter });
    return [...outer.map(piece(true)), ...shared.map(piece(false))];
  });
}
