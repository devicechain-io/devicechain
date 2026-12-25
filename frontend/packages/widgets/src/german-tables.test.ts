// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment node
/// <reference types="node" />

import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { expect, it } from 'vitest';

const SRC = dirname(fileURLToPath(import.meta.url));

// A widget source with Chinese words and no German ones shows English in a German Console.
const lacksGerman = (source: string) => {
  const code = source.replace(/\/\/.*$/gm, '');
  return /[\u3400-\u9fff]{2}/u.test(code) && !/'de'|\bde\b\s*[:=]|\bDE\b|\bDE_|_DE\b/.test(code);
};

it('has German wherever a widget source has Chinese', () => {
  expect(lacksGerman("const WORDS = { en: 'Close', 'zh-CN': '关闭' };")).toBe(true);
  expect(lacksGerman("const WORDS = { en: 'Close', de: 'Schließen', 'zh-CN': '关闭' };")).toBe(false);
  const files = [SRC, join(SRC, '../../widget-sdk/src')].flatMap((dir) =>
    readdirSync(dir, { recursive: true, encoding: 'utf8' }).filter((f) => /\.tsx?$/.test(f) && !/\.test\./.test(f)).map((f) => join(dir, f)));
  expect(files.length).toBeGreaterThan(100);
  expect(files.filter((f) => lacksGerman(readFileSync(f, 'utf8'))).map((f) => relative(SRC, f))).toEqual([]);
});
