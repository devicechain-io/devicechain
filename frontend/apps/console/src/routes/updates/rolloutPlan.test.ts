// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { addCohort, buildCohorts, cohortProblems, type CohortDraft } from './rolloutPlan';

const percent = (id: number, percentage: number, name = `c${id}`): CohortDraft => ({ id, kind: 'percentage', name, groupToken: '', percentage, approval: false });
const canary = (id: number, groupToken: string, name = `c${id}`): CohortDraft => ({ id, kind: 'group', name, groupToken, percentage: 0, approval: true });

describe('cohort plan', () => {
  it('gives an added cohort a name nothing in the plan has', () => {
    const name = (n: number) => `Canary ${n}`;
    const two = addCohort(addCohort([], 'group', name), 'group', name);
    expect(addCohort(two.slice(1), 'group', name).map((c) => c.name)).toEqual(['Canary 2', 'Canary 3']);
  });

  it('keeps canary groups before percentages, whatever order they are added in', () => {
    let plan = addCohort([], 'percentage', () => 'a');
    plan = addCohort(plan, 'group', () => 'b');
    plan = addCohort(plan, 'group', () => 'c');
    plan = addCohort(plan, 'percentage', () => 'd');
    expect(plan.map((c) => c.name)).toEqual(['b', 'c', 'a', 'd']);
    expect(plan.map((c) => c.percentage)).toEqual([0, 0, 10, 20]);
    expect(new Set(plan.map((c) => c.id)).size).toBe(4);
  });

  it('names the first problem of each cohort', () => {
    expect(cohortProblems([canary(1, 'lab'), percent(2, 10), percent(3, 50)], 'rest')).toEqual([undefined, undefined, undefined]);
    expect(cohortProblems([percent(1, 10, ' '), percent(2, 10), percent(3, 100), percent(4, 0)], 'rest')).toEqual([
      'cohortNameNeeded', 'cohortPercentInvalid', 'cohortPercentInvalid', 'cohortPercentInvalid',
    ]);
    expect(cohortProblems([canary(1, ''), canary(2, 'lab', 'rest'), canary(3, 'lab', 'x'), percent(4, 5, 'x')], 'rest')).toEqual([
      'cohortGroupNeeded', 'cohortNameTaken', 'cohortGroupTaken', 'cohortNameTaken',
    ]);
    // The service counts bytes, not characters.
    expect(cohortProblems([percent(1, 10, '批'.repeat(43))], 'rest')).toEqual(['cohortNameNeeded']);
  });

  it('refuses a canary that is empty, outside the fleet or named twice', async () => {
    const members: Record<string, string[]> = { fleet: ['a', 'b'], lab: ['a'], more: ['b', 'a'], none: [], away: ['z'] };
    const build = (...plan: CohortDraft[]) => buildCohorts(plan, 'rest', 'fleet', async (g) => members[g]);
    await expect(build(canary(1, 'none'))).rejects.toMatchObject({ key: 'canaryEmpty', values: { group: 'none' } });
    await expect(build(canary(1, 'away'))).rejects.toMatchObject({ key: 'canaryOutside', values: { device: 'z' } });
    await expect(build(canary(1, 'lab'), canary(2, 'more'))).rejects.toMatchObject({ key: 'canaryRepeated', values: { device: 'a' } });
    await expect(build(canary(1, 'lab'))).resolves.toEqual([
      { name: 'c1', manualPromotion: true, deviceTokens: ['a'] },
      { name: 'rest', percentage: 100 },
    ]);
  });
});
