// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The server answers in codes. Every one of them has words in every language.
import { readFileSync } from 'node:fs';
import { expect, it } from 'vitest';
import { alarmTerms } from './compare';

const sdl = readFileSync('../../../backend/services/device-management/graphql/schema.graphql', 'utf8');
const codes = (name: string) => {
  const body = new RegExp(`enum ${name} \\{([^}]*)\\}`).exec(sdl)![1];
  return [...body.replace(/"""[^"]*"""/g, '').matchAll(/[A-Z_]+/g)].map(([code]) => code);
};
const files = import.meta.glob('../../i18n/locales/*/automationPackages.json', { eager: true }) as Record<string, { default: Record<string, string> }>;

it.each([['refusal', 'Refusal', 9], ['reason', 'ExportReason', 9], ['missing', 'Missing', 3], ['rule', 'RuleRefusal', 18]])('has words for every %s', (prefix, name, count) => {
  const all = codes(`AutomationPackage${name}`);
  expect(all).toHaveLength(count);
  expect(Object.keys(files)).toHaveLength(4);
  for (const [file, { default: words }] of Object.entries(files)) {
    expect(all.filter((code) => !words[`${prefix}_${code}`]), file).toEqual([]);
  }
});

const simple = { type: 'duration', severity: 'major', when: { metric: 't', op: 'gt', threshold: 8 }, hold: '1m30s', actions: [{ type: 'raiseAlarm' }] };

it('reads a rule with one fixed limit', () => {
  expect(alarmTerms(JSON.stringify(simple))).toEqual({ metric: 't', op: 'gt', threshold: 8, forSeconds: 90, severity: 'major' });
});

it.each([
  ['a second condition', { ...simple, when: { ...simple.when, all: [] } }], ['another action', { ...simple, actions: [{ type: 'sendCommand' }] }],
  ['a guarded alarm', { ...simple, actions: [{ type: 'raiseAlarm', guard: 'x' }] }], ['a field it does not know', { ...simple, clear: {} }],
  ['a part of a second', { ...simple, hold: '1500ms' }], ['no rule', null],
])('does not claim to read %s', (_, definition) => {
  expect(alarmTerms(JSON.stringify(definition))).toBeNull();
});
