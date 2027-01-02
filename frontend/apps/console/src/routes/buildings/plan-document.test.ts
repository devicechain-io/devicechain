// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readdirSync, readFileSync } from 'node:fs';
import { expect, it } from 'vitest';
import { parsePlan, samePlan, trimmed, withFloor } from './plan-document';

// The very documents the service decodes, saves, publishes and restores.
// Use the wire JSON as the expectation, independently of the editor's comparison.
const directory = '../../../backend/services/device-management/model/testdata/building-plans';
const plans = readdirSync(directory).filter((file) => file.endsWith('.json')).map((file) => ({
  name: file,
  text: readFileSync(`${directory}/${file}`, 'utf8'),
}));

it.each(plans)('opens and saves $name without changing its document', ({ text }) => {
  const expected: unknown = JSON.parse(text);
  const plan = parsePlan(text);
  expect(plan).toStrictEqual(expected);
  if (plan === null) throw new Error('Expected an editable document');

  const sent = JSON.stringify(trimmed(plan));
  expect(JSON.parse(sent)).toStrictEqual(expected);
  const stored = parsePlan(sent);
  expect(stored).toStrictEqual(expected);
  expect(samePlan(plan, stored!)).toBe(true);
});

it.each(plans)('keeps every other field when a floor is renamed in $name', ({ text }) => {
  const plan = parsePlan(text)!;
  const ground = plan.floors.find((floor) => floor.order === 0)!;
  const edited = withFloor(plan, ground.key, { name: '  Lobby  ' });
  const sent = JSON.stringify(trimmed(edited));

  const expected = JSON.parse(text) as typeof plan;
  expected.floors.find((floor) => floor.order === 0)!.name = 'Lobby';
  expect(JSON.parse(sent)).toStrictEqual(expected);
  expect(samePlan(plan, expected)).toBe(false);
  expect(samePlan(parsePlan(sent)!, expected)).toBe(true);
  expect(plan).toStrictEqual(JSON.parse(text));
});

it('distinguishes an empty v3 equipment list from a missing field', () => {
  const empty = parsePlan(plans.find(({ name }) => name === 'v3-empty.json')!.text)!;
  expect(empty.equipment).toStrictEqual([]);
  const missing = { ...empty };
  delete missing.equipment;
  expect(samePlan(empty, missing)).toBe(false);
});
