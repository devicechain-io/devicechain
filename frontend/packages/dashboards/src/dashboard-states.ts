// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { isValidToken } from '@devicechain/client';
import { schemaVersionFor, STATES_SCHEMA_VERSION } from './types';
import type { DashboardDefinition, KnownWidgetInstance, SlotDefinition, WidgetInstance } from './types';

export const MAX_STATE_DEPTH = 12;
const STATE_PARAM = 'boardState';
const DEVICE_CLICK_WIDGETS = new Set(['table', 'fleet-table', 'alarm-table', 'map', 'latest-card']);

export interface StateFrame {
  id: string;
  deviceToken?: string;
}

export function isDashboardStateId(value: unknown): value is string {
  return typeof value === 'string' && /^[a-zA-Z0-9_-]{1,64}$/.test(value);
}

export function isStateDeviceSlot(slot: SlotDefinition | undefined): boolean {
  return slot?.type === 'device' && !slot.scope;
}

export function canPushState(widget: WidgetInstance): widget is KnownWidgetInstance {
  return DEVICE_CLICK_WIDGETS.has(widget.type);
}

export function widgetStateTarget(widget: WidgetInstance): string | undefined {
  return canPushState(widget) ? widget.pushState : undefined;
}

export function readStateStack(search: string): StateFrame[] | null {
  const entries = new URLSearchParams(search).getAll(STATE_PARAM);
  if (entries.length > MAX_STATE_DEPTH) return null;
  const frames: StateFrame[] = [];
  for (const entry of entries) {
    const [id, deviceToken, extra] = entry.split('~');
    if (!isDashboardStateId(id) || extra !== undefined || (deviceToken !== undefined && !isValidToken(deviceToken))) return null;
    frames.push(deviceToken === undefined ? { id } : { id, deviceToken });
  }
  return frames;
}

export function withStateStack(search: string, stack: readonly StateFrame[]): URLSearchParams {
  const params = new URLSearchParams(search);
  params.delete(STATE_PARAM);
  for (const { id, deviceToken } of stack) params.append(STATE_PARAM, deviceToken ? `${id}~${deviceToken}` : id);
  return params;
}

/** Resolve each edge against the widgets in the previous layout. */
export function resolveStateStack(definition: DashboardDefinition, stack: readonly StateFrame[] | null) {
  if (!stack || stack.length > MAX_STATE_DEPTH) return null;
  let widgets = definition.widgets;
  const names: string[] = [];
  let device: { slot: string; token: string } | undefined;
  for (const { id, deviceToken } of stack) {
    const state = definition.states?.find((candidate) => candidate.id === id);
    if (!state || !widgets.some((widget) => widgetStateTarget(widget) === id)) return null;
    const slot = state.deviceSlot;
    if (slot) {
      const slots = definition.slots ?? {};
      if (!deviceToken || !isValidToken(deviceToken) ||
          !Object.prototype.hasOwnProperty.call(slots, slot) || !isStateDeviceSlot(slots[slot])) return null;
      device = { slot, token: deviceToken };
    } else {
      if (deviceToken !== undefined) return null;
      device = undefined;
    }
    widgets = state.widgets;
    names.push(state.name.trim() || state.id);
  }
  return { widgets, names, device };
}

export function pushDashboardState(
  definition: DashboardDefinition, stack: readonly StateFrame[], id: string, deviceToken: string,
): StateFrame[] | null {
  const state = definition.states?.find((candidate) => candidate.id === id);
  const next = [...stack, state?.deviceSlot ? { id, deviceToken } : { id }];
  return resolveStateStack(definition, next) ? next : null;
}

export function popDashboardState(stack: readonly StateFrame[], depth = stack.length - 1): StateFrame[] {
  return stack.slice(0, Math.max(0, depth));
}

export function dashboardWidgets(definition: Pick<DashboardDefinition, 'widgets' | 'states'>): WidgetInstance[] {
  return definition.states?.length
    ? [...definition.widgets, ...definition.states.flatMap(({ widgets }) => widgets)]
    : definition.widgets;
}

/** True when the board carries something a release without detail states would silently drop. */
export function usesDashboardStates(definition: Pick<DashboardDefinition, 'widgets' | 'states' | 'canvas'>): boolean {
  return definition.canvas.fullPage === true || !!definition.states?.length ||
    dashboardWidgets(definition).some((widget) => widgetStateTarget(widget) !== undefined);
}

/**
 * The format a board is written in: the states format when it carries states or any other
 * board-level field a release without them would silently drop (the wallboard evidence
 * opt-in and the fleet inventory slot), else palette-driven. That format is one an older
 * release refuses whole.
 */
export function schemaVersionOf(
  definition: Pick<DashboardDefinition, 'widgets' | 'states' | 'canvas' | 'wallboardEvidence' | 'inventorySlot'>,
): number {
  return usesDashboardStates(definition) || definition.wallboardEvidence === true || definition.inventorySlot !== undefined
    ? STATES_SCHEMA_VERSION : schemaVersionFor(definition.canvas);
}
