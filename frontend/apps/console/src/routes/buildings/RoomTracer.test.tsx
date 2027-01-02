// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, expect, it } from 'vitest';
import { picture } from './fixtures.testutil';
import { RoomTracer, roomProblems, type TracedRoom } from './RoomTracer';
import { toPixels, toScreen, zoomed, type Point } from './transform';

const shown = { ...picture, url: 'blob:floor' };
const next: TracedRoom = { key: 'cold', name: 'Cold store', kind: 'ROOM', polygon: [[10, 0], [18, 0], [18, 8], [10, 8]] };
let rooms: readonly TracedRoom[];
function Editor({ start }: { start: TracedRoom[] }) {
  const [now, set] = useState<readonly TracedRoom[]>(start);
  const [outline, setOutline] = useState<Point[]>();
  rooms = now;
  return <RoomTracer picture={shown} lie={picture} rooms={now} outline={outline} onOutline={setOutline} onChange={set} />;
}
const show = (...start: TracedRoom[]) => render(<Editor start={start} />);
afterEach(cleanup);

const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }));
const canvas = () => screen.getByTestId('canvas');
/** Where the browser would show a place, with the zoom the page has. jsdom measures nothing, so the canvas is 720 by 480. */
let zoom = 1;
const at = (place: Point) => {
  const [clientX, clientY] = toScreen(zoomed({ left: 0, top: 0, width: 1000, height: 700 }, { width: 720, height: 480 }, { times: zoom, centre: [500, 350] }), toPixels(picture, place));
  return { clientX, clientY, button: 0, pointerId: 1 };
};
const click = (place: Point) => { fireEvent.pointerDown(canvas(), at(place)); fireEvent.pointerUp(canvas(), at(place)); };
const keys = (...names: string[]) => names.forEach((key) => fireEvent.keyDown(canvas(), key.startsWith('^') ? { key: key.slice(1), shiftKey: true } : { key }));
const near = (got: readonly (readonly number[])[], want: Point[], by = 0.03) => {
  expect(got.length).toBe(want.length);
  got.forEach((p, i) => expect(Math.hypot(p[0] - want[i][0], p[1] - want[i][1])).toBeLessThan(by));
};

it.each([1, 1.5 ** 3])('a room is drawn by clicking its corners and the first one again, in metres at any zoom: %s', (times) => {
  zoom = times;
  show();
  press('Draw a room');
  for (let i = times; i > 1; i /= 1.5) press('Zoom in');
  const corners: Point[] = [[8, 5], [11, 5], [11, 7], [8, 7]];
  [...corners, corners[0]].forEach(click);
  zoom = 1;
  near(rooms[0].polygon, corners);
  expect((screen.getByLabelText('Name of the room') as HTMLInputElement).value).toBe('Room 1');
});

it('asks for a name only until the new room has one', () => {
  show();
  press('Draw a room');
  const corners: Point[] = [[8, 5], [11, 5], [11, 7], [8, 7]];
  [...corners, corners[0]].forEach(click);
  expect(screen.getByRole('status').textContent).toBe('Room 1 is closed. Give it a name.');
  fireEvent.change(screen.getByLabelText('Name of the room'), { target: { value: 'Office' } });
  expect(screen.getByRole('status').textContent).toBe('');
});

it('the keyboard alone draws a room, takes a corner back and stops', () => {
  show();
  press('Draw a room');
  keys('Enter');
  expect(screen.getByRole('status').textContent).toMatch(/Corner 1 set: 9.2 m right, 5.8 m ahead/);
  keys('^ArrowRight', 'Enter', '^ArrowUp', 'Enter', 'ArrowLeft', 'Enter', 'Backspace');
  expect(screen.getByRole('status').textContent).toMatch(/last corner was taken back/);
  keys('^ArrowLeft', 'ArrowRight', 'Enter');
  press('Close room');
  const [a, b, c, d] = rooms[0].polygon;
  expect(b[1]).toBe(a[1]);
  expect(c[0]).toBe(b[0]);
  expect(d).toEqual([a[0], c[1]]);
  expect(b[0] - a[0]).toBeGreaterThan(1);
  press('Back to all rooms');
  press('Draw a room');
  keys('Enter', 'Escape');
  expect(rooms).toHaveLength(1);
  expect(screen.getByRole('button', { name: 'Draw a room' })).toBeTruthy();
});

it('a corner near a neighbour takes over its place, so that both share the wall', () => {
  show(next);
  press('Draw a room');
  ([[7, 0.1], [9.95, 0.05], [10.05, 7.9], [7, 7.9], [7, 0.1]] as Point[]).forEach(click);
  expect(rooms[1].polygon[1]).toEqual([10, 0]);
  expect(rooms[1].polygon[2]).toEqual([10, 8]);
});

it('a room over another one or with crossing walls is not closed, and the reason is said', () => {
  show(next);
  press('Draw a room');
  ([[8, 2], [14, 2], [14, 6]] as Point[]).forEach(click);
  press('Close room');
  expect(screen.getByRole('status').textContent).toMatch(/partly over another one/);
  expect(rooms).toHaveLength(1);
});

it('corners are typed, added and removed as numbers, and dragged in the drawing', () => {
  show(next);
  click([14, 4]);
  const ahead = screen.getByRole('spinbutton', { name: 'Corner 3, metres ahead' });
  fireEvent.change(ahead, { target: { value: '9.5' } });
  expect(rooms[0].polygon[2]).toEqual([18, 9.5]);
  fireEvent.change(screen.getByRole('spinbutton', { name: 'New corner, metres to the right' }), { target: { value: '9' } });
  fireEvent.change(screen.getByRole('spinbutton', { name: 'New corner, metres ahead' }), { target: { value: '4' } });
  press('Add corner');
  expect(rooms[0].polygon[4]).toEqual([9, 4]);
  press('Remove corner 5');
  expect(rooms[0].polygon).toHaveLength(4);
  const grip = canvas().querySelector('[data-corner="2"]')!;
  fireEvent.pointerDown(grip, at([18, 9.5]));
  fireEvent.pointerMove(canvas(), at([16, 7]));
  fireEvent.pointerUp(canvas(), at([16, 7]));
  near([rooms[0].polygon[2]], [[16, 7]]);
});

it('a changed room says what is wrong with it, here and in the list', () => {
  show(next);
  click([14, 4]);
  fireEvent.change(screen.getByRole('spinbutton', { name: 'Corner 3, metres to the right' }), { target: { value: '10' } });
  fireEvent.change(screen.getByRole('spinbutton', { name: 'Corner 3, metres ahead' }), { target: { value: '-1' } });
  expect(screen.getByText(/walls of this room cross/)).toBeTruthy();
  press('Back to all rooms');
  expect(within(screen.getByRole('list', { name: 'Rooms' })).getByText('Needs work')).toBeTruthy();
});

it('a dragged picture moves and sets no point', () => {
  show();
  press('Draw a room');
  fireEvent.pointerDown(canvas(), at([5, 5]));
  fireEvent.pointerMove(canvas(), at([8, 5]));
  fireEvent.pointerUp(canvas(), at([8, 5]));
  expect(screen.queryByText(/Corner 1 set/)).toBeNull();
});

it('looks at two thousand rooms whose bounds all cross together, not each beside every other', () => {
  const strips = Array.from({ length: 2000 }, (_, i): TracedRoom => ({ key: `r${i}`, name: 'R', kind: 'ROOM', polygon: [[i * 0.2, 0], [i * 0.2 + 0.1, 0], [i * 0.2 + 1000.1, 1000], [i * 0.2 + 1000, 1000]] }));
  const wide = { picture: { url: null, widthPx: 6000, heightPx: 6000 }, lie: { originX: 100, originY: 5900, metresPerPixel: 0.25, turnDegrees: 0 } };
  const start = performance.now();
  expect(roomProblems(strips, wide).size).toBe(0);
  expect(performance.now() - start).toBeLessThan(5000); // about 30 s beside every other
  // Both of a pair are named, whichever came first.
  const over = { ...strips[7], key: 'over', polygon: strips[1500].polygon };
  const found = roomProblems([...strips, over], wide);
  expect([...found].map(([{ key }, problem]) => [key, problem]).sort()).toEqual([['over', 'overlaps'], ['r1500', 'overlaps']]);
}, 60_000);
