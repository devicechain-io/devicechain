// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { resolve } from 'node:path';
import { expect, it } from 'vitest';

import { nativeControls, scanNativeControls } from '../tools/native-controls';

it('routes widget controls through the control library', () => {
  expect(scanNativeControls(resolve('src'))).toEqual([]);
});

it.each([
  ['select', '<select />', '<select>'],
  ...['date', 'datetime-local', 'time', 'number', 'range', 'color'].map((type) =>
    [type, `<input type={"${type}"} />`, `<input type="${type}">`]),
  ['details', '<details />', '<details>'],
  ['progress', '<progress />', '<progress>'],
  ['native title', '<span title={"detail"} />', 'title'],
  ['SVG title', '<svg><title>Detail</title></svg>', '<title>'],
  ['browser confirmation', '<button onClick={() => window.confirm("Send?")} />', 'window.confirm'],
])('rejects a planted %s control', (_kind, source, result) => {
  expect(nativeControls(`const planted = ${source};`)).toContain(`1 ${result}`);
});

it('accepts title props on components and ignores code in strings and comments', () => {
  expect(nativeControls('const view = <WidgetFrame title="detail" />; // <details>\nconst markup = "<select>";')).toEqual([]);
});

it('walks the source and options of a dynamic import', () => {
  expect(nativeControls(`
    const load = () => import(window.confirm("Load?") ? "./a" : "./b", {
      with: { type: globalThis["prompt"]("Type?") }
    });
  `)).toEqual(['2 window.confirm', '3 globalThis.prompt']);
});

it('ignores qualified TypeScript heritage names and scans runtime class bases', () => {
  expect(nativeControls(`
    interface Widget extends window.confirm {}
    class View implements globalThis.prompt.Widget {}
    class RuntimeView extends window.confirm {}
  `)).toEqual(['4 window.confirm']);
});
