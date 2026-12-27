// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { unresolvedWidgets } from '@devicechain/dashboards';
import { validateDefinitionOptions } from '@devicechain/widgets';
import en from '@/i18n/locales/en/solutionSetup.json';
// Imported ?raw: a .json import makes tsc read the file, and the console image builds without
// backend/ in its context.
import SERVED_JSON from '../../../../../../backend/services/event-processing/internal/solution/testdata/templates.json?raw';
import { changeReading, idSeed, LAYOUTS, newAlarm, newReading, recipeDashboard, templateRecipe, TEMPLATES } from './recipe';

const t = (key: string) => (en as Record<string, string>)[key] ?? `missing ${key}`;

describe('solution templates', () => {
  // The service compiles and tests the same file in its own suite, so a template it would refuse
  // cannot ship.
  it('are the recipes the service is tested against', () => {
    const recipes = TEMPLATES.map(({ id }) => ({ ...templateRecipe(id, t), token: id.toLowerCase() }));
    expect(recipes).toEqual(JSON.parse(SERVED_JSON));
  });

  it.each(TEMPLATES.flatMap(({ id }) => LAYOUTS.map((dashboard) => [id, dashboard] as const)))(
    'draw a publishable dashboard: %s as %s',
    (id, dashboard) => {
      const recipe = { ...templateRecipe(id, t), dashboard };
      const definition = recipeDashboard(recipe, t);
      expect(unresolvedWidgets(definition)).toEqual([]);
      expect(validateDefinitionOptions(definition)).toEqual([]);
      const shown = JSON.stringify(definition);
      expect(shown).not.toContain('missing ');
      if (dashboard !== 'alarms') for (const m of recipe.metrics) expect(shown).toContain(`"measurement":"${m.key}"`);
    },
  );
});

describe('editing a recipe', () => {
  const recipe = templateRecipe('alarms', t);

  it('moves the alarms along when a reading is renamed', () => {
    const next = changeReading(recipe, 0, { ...recipe.metrics[0], key: 'temp' });
    expect(next.alarms.map((a) => a.metric)).toEqual(['temp', 'temp', 'running']);
  });

  it('gives an alarm the comparison its reading takes, and asks for the limit again', () => {
    const next = changeReading(recipe, 1, { ...recipe.metrics[1], dataType: 'DOUBLE' });
    expect(next.alarms[2]).toMatchObject({ metric: 'running', op: 'gt', threshold: null });
    expect(changeReading(next, 1, recipe.metrics[1]).alarms[2]).toMatchObject({ op: 'eq', threshold: 1 });
  });

  it('never reuses a key for a new entry', () => {
    const one = { ...recipe, metrics: [...recipe.metrics, newReading(recipe)] };
    expect(newReading(one).key).toBe('reading-2');
    expect(newAlarm(recipe)).toMatchObject({ key: 'alarm-1', metric: 'temperature', threshold: null });
  });
});

it.each([['Kühlraum Straße', 'kuehlraum strasse'], ['Cámara frigorífica', 'camara frigorifica'], ['Cold room', 'cold room']])(
  'spells %s for the ID generator', (name, seed) => expect(idSeed(name)).toBe(seed),
);
