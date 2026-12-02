// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  DEFAULT_GRID,
  clampSpan,
  parseDashboardDefinition,
  spanLimitsOfLayout,
  type DashboardDefinition,
  type SpanLimits,
  type WidgetDescriptor,
  type WidgetSpan,
} from '@devicechain/dashboards';
import type { WidgetRegistry } from '@devicechain/host-widgets';

export const LAB_WIDGET_ID = 'lab-widget';
export const LAB_MEASUREMENT = 'lab_value';

export type SpanChoice = 'min' | 'default' | 'max' | 'custom';

// The limits the widget declares, read by the SAME function the renderer's reflow and the editor
// use (spanLimitsOfLayout): the lab keeps no second idea of what "minimum" means.
export function limitsOf(descriptor: WidgetDescriptor): SpanLimits | undefined {
  return spanLimitsOfLayout(descriptor.layout);
}

export interface ResolvedSpan {
  span: WidgetSpan;
  // True when the requested span was outside the widget's limits (or the board) and was held in.
  clamped: boolean;
}

// resolveSpan turns a request into the span the board is drawn at. EVERY request goes through
// clampSpan, the editor's own clamp, so the lab can never preview a size the editor would refuse.
export function resolveSpan(descriptor: WidgetDescriptor, choice: SpanChoice, custom: WidgetSpan, columns = DEFAULT_GRID.columns): ResolvedSpan {
  const limits = limitsOf(descriptor);
  const fallback = descriptor.layout?.defaultSpan ?? { cols: 4, rows: 2 };
  const requested =
    choice === 'min'
      ? { cols: limits?.minSpan?.cols ?? 1, rows: limits?.minSpan?.rows ?? 1 }
      : choice === 'max'
        ? { cols: limits?.maxSpan?.cols ?? columns, rows: limits?.maxSpan?.rows ?? fallback.rows * 2 }
        : choice === 'custom'
          ? custom
          : fallback;
  const span = clampSpan(requested, limits, columns);
  return { span, clamped: span.cols !== requested.cols || span.rows !== requested.rows };
}

// buildLabDefinition writes the widget as the console would store it (one widget, bound to a
// device when its descriptor takes a datasource) and parses it THROUGH THE REGISTRY'S CATALOG,
// the one host path: a widget the catalog cannot place comes back as the placeholder, as it would
// in a real board.
export function buildLabDefinition(registry: WidgetRegistry, type: string, span: WidgetSpan): DashboardDefinition {
  const descriptor = registry.descriptor(type);
  if (!descriptor) throw new Error(`no widget ${type} in the registry`);
  const raw = {
    title: `Lab: ${descriptor.display.title}`,
    widgets: [
      {
        id: LAB_WIDGET_ID,
        type,
        widget: { version: descriptor.version, optionsVersion: descriptor.optionsVersion, sdkApiVersion: descriptor.sdkApiVersion },
        layout: { base: { mode: 'grid', col: 0, row: 0, cols: span.cols, rows: span.rows } },
        ...(descriptor.datasource.mode === 'none'
          ? {}
          : { datasource: { kind: 'device', deviceToken: 'lab-device', measurements: [LAB_MEASUREMENT] } }),
        options: { ...descriptor.defaults },
      },
    ],
  };
  return parseDashboardDefinition(raw, { catalog: registry.catalog });
}
