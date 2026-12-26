// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the browser remembers of a setup, and the creation it resumes.
//
// Approving freezes the exact documents and gives them a request id, and both are stored BEFORE the
// first write. Whatever happens next (a closed tab, a lost answer), creating again sends the same
// documents under the same id: device management replays its receipt, and an identical dashboard
// already there counts as created. Nothing is created twice and nothing is overwritten.
import type { DecodedClaims, RequestOptions } from '@devicechain/client';
import { tenantSession } from '@/auth/tenantSession';
import { createDashboard, getDashboard } from '@/lib/api/dashboards';
import { getDeviceProfile, getDeviceType } from '@/lib/api/device-management';
import { stageSolutionDevices } from '@/lib/api/solution-devices';
import { newUuid } from '@/lib/uuid';
import { isEditConflict } from '@/routes/admin/useEditFields';
import { stableStringify } from '@/routes/device-profiles/rule-equal';
import type { Recipe } from './recipe';

export interface ApprovedPlan {
  requestId: string;
  deviceBundleJson: string;
  dashboard: { token: string; name: string; description: string; definition: string };
  devicesDone?: boolean;
  dashboardDone?: boolean;
}

export interface SavedSetup {
  recipe: Recipe;
  approved?: ApprovedPlan;
}

export function setupKey(claims: DecodedClaims | null): string {
  return `dc.solution.setup:${claims?.tenant ?? ''}:${claims?.username ?? ''}`;
}

export function loadSetup(key: string): SavedSetup | null {
  try {
    const saved = JSON.parse(window.localStorage.getItem(key) ?? 'null') as SavedSetup | null;
    const r = saved?.recipe;
    if (r?.version !== 1 || !Array.isArray(r.metrics) || !Array.isArray(r.alarms)) return null;
    const a = saved?.approved;
    if (a && !(a.requestId && a.deviceBundleJson && a.dashboard?.token && a.dashboard.definition)) return null;
    return saved;
  } catch {
    return null; // Unreadable or blocked storage: start afresh.
  }
}

/**
 * `own` is the request this tab is creating or ending, if any. Without an approval of its own, a tab
 * never replaces another tab's creation in progress: that record is the only way to finish it.
 */
export function saveSetup(key: string, setup: SavedSetup | null, own?: string): void {
  const stored = loadSetup(key)?.approved;
  if (!setup?.approved && stored && stored.requestId !== own && !(stored.devicesDone && stored.dashboardDone)) return;
  try {
    if (setup) window.localStorage.setItem(key, JSON.stringify(setup));
    else window.localStorage.removeItem(key);
  } catch {
    // Storage blocked or full: the setup lives as long as the page.
  }
}

export function approve(token: string, name: string, description: string, deviceBundleJson: string, definition: string): ApprovedPlan {
  return { requestId: newUuid(), deviceBundleJson, dashboard: { token, name, description, definition } };
}

/** What already uses the ID, so the plan is not approved only to be refused. */
export async function idInUse(token: string, options?: RequestOptions): Promise<boolean> {
  const found = await Promise.all([getDeviceProfile(token, options), getDeviceType(token, options), getDashboard(token, options)]);
  return found.some((entity) => entity !== null);
}

/** A dashboard with the plan's ID exists and is not the one in the plan. */
export class DashboardDiffersError extends Error {}

/** The ID was taken between the review and the approval, so this plan created nothing. */
export class IdTakenError extends Error {}

/** On a retry: what has the plan's ID is not, or no longer, what the first try created. */
export class SetupReplacedError extends Error {}

/**
 * Creates what is not created yet. `save` is given the plan after each step that finished. Every
 * call belongs to the session it was approved in: after a tenant switch or a new sign-in nothing more is sent.
 *
 * The devices are sent until all is done: a repeat creates nothing, and it is what tells a `retry`
 * that they were replaced or deleted since.
 */
export async function createSolution(plan: ApprovedPlan, save: (plan: ApprovedPlan) => void, retry = false): Promise<ApprovedPlan> {
  if (plan.dashboardDone) return plan;
  const owner = tenantSession;
  const options = { ownsSession: () => owner === tenantSession };
  const { token, name, description, definition } = plan.dashboard;
  try {
    await stageSolutionDevices(plan.requestId, plan.deviceBundleJson, options);
  } catch (err) {
    if (isEditConflict(err)) {
      if (retry) {
        save({ ...plan, devicesDone: false });
        throw new SetupReplacedError(token);
      }
      // All or nothing: a first try that is refused created nothing.
      if (await idInUse(token, options).catch(() => false)) throw new IdTakenError(token);
    }
    throw err;
  }
  save({ ...plan, devicesDone: true });

  const found = await getDashboard(token, options);
  if (!found) await createDashboard({ token, name, description, definition }, options);
  else if (found.name !== name || (found.description ?? '') !== description || found.publishedVersion != null
    || !sameJson(found.definition, definition)) throw new DashboardDiffersError(token);
  const done = { ...plan, devicesDone: true, dashboardDone: true };
  save(done);
  return done;
}

function sameJson(a: string, b: string): boolean {
  return stableStringify(JSON.parse(a)) === stableStringify(JSON.parse(b));
}
