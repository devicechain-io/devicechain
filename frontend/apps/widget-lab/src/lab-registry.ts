// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createHostWidgetRegistry, type WidgetRegistry } from '@devicechain/host-widgets';
import { WidgetRegistryError, type ErasedWidgetDefinition } from '@devicechain/widget-sdk';
import type { DescriptorIssue } from '@devicechain/dashboards';
import { createElement, type ComponentType } from 'react';

// What a widget does when the lab asks it to fail. The switch is read at render time, so a test
// (or the lab's own "fix and retry") can flip it and let the host's own Reset recover the widget
// without remounting anything.
export interface FaultSwitch {
  throwing: boolean;
}

export function createFaultSwitch(throwing = false): FaultSwitch {
  return { throwing };
}

export const LAB_FAULT_MESSAGE = 'lab: the widget threw while rendering';

// withFault wraps the component of the ONE widget under test so it throws while the switch is on.
// The descriptor is untouched: only the implementation is wrapped, so the registry validates the
// widget exactly as it would unwrapped.
//
// The original is RENDERED through React, never called: a widget may be a memo, forwardRef or lazy
// object, or a class, all of which the registry accepts and the host renders as an element. A
// direct call would work only for a plain function and show every other form as a render failure.
export function withFault(definition: ErasedWidgetDefinition, fault: FaultSwitch): ErasedWidgetDefinition {
  const original = definition.implementation.component;
  const faulty = ((props: Record<string, unknown>) => {
    if (fault.throwing) throw new Error(LAB_FAULT_MESSAGE);
    return createElement(original as ComponentType<Record<string, unknown>>, props);
  }) as typeof original;
  return { ...definition, implementation: { ...definition.implementation, component: faulty } };
}

export type RegistryResult =
  | { ok: true; registry: WidgetRegistry }
  | { ok: false; issues: readonly DescriptorIssue[] };

// buildLabRegistry composes the widgets under test with the built-ins through the host's own
// factory, i.e. through createWidgetRegistry: every descriptor invariant, duplicate id and
// implementation shape is checked there, and ALL the problems come back so they are fixed in
// one pass. A refusal is returned as data for the page to show; nothing is rendered from a
// registry that was refused.
export function buildLabRegistry(widgets: readonly ErasedWidgetDefinition[]): RegistryResult {
  try {
    return { ok: true, registry: createHostWidgetRegistry(widgets) };
  } catch (err) {
    if (err instanceof WidgetRegistryError) return { ok: false, issues: err.issues };
    throw err;
  }
}
