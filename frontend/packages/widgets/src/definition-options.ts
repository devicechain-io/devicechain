// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The definition-level layer over validateWidgetOptions: "is every widget on this
// board configured with options the renderer actually reads?"
//
// WHY IT IS A SEPARATE FUNCTION RATHER THAN A LOOP AT EACH CALL SITE. Every consumer
// wants the same three things — walk the widgets, keep the issues, and know WHICH
// widget each belongs to — and the third is the one a hand-rolled loop forgets. An
// issue reported without its widget id tells an author that `commandName` is missing
// on a board with three command buttons, which is a report they cannot act on.
//
// 🔑 THE OPTION SCHEMAS ARE TYPESCRIPT, AND THAT DECIDES WHERE THE GATE CAN LIVE.
// dashboard-management stores a definition as opaque JSON and checks only that it is
// a JSON object; it is Go, so it cannot run these schemas, and a Go copy of them
// would be a THIRD representation of the same table (the reason ADR-076 declined a
// cross-language widget manifest). So the strictness belongs to whoever PRODUCES a
// definition, and 🔴 EACH PRODUCER HAS TO WIRE IT FOR ITSELF — there is no chokepoint
// downstream that would catch a producer nobody thought about:
//
//   • the console, by its publish action (apps/console/src/lib/api/dashboards.ts);
//   • the sim, by the golden-fixture gate over frontend/testdata/sim-dashboards, which
//     covers every dashboard of every REGISTERED scenario. It was widgetlab-only when
//     this function was written, and the sentence here claimed otherwise — buildingpulse,
//     the demo board, was gated by nothing. Two reviewers found the same overclaim
//     independently. The gate walks sim.Registry now, so the claim is true by
//     construction rather than by a list someone has to remember to extend.
//
// Anything ELSE writing a definition — raw GraphQL, a future importer — is unchecked,
// because dashboard-management deliberately validates nothing. This is not the
// server-side, ADR-044-style publish gate it superficially resembles, and calling it one
// would misdescribe exactly which documents are protected.

import {
  dashboardWidgets,
  UNKNOWN_WIDGET_TYPE,
  validateOptions,
  type DashboardDefinition,
  type WidgetCatalog,
  type WidgetDescriptor,
  type WidgetInstance,
} from '@devicechain/dashboards';

import { builtinWidgetCatalog } from './builtin-descriptors';
import type { OptionIssue } from './options';

// A DefinitionOptionIssue is an OptionIssue plus the widget that carries it.
//
// It deliberately carries the ID and nothing friendlier. An earlier version also read
// `options.title` so a consumer could label the issue — and that one read, purely for
// presentation, put this file into the option-read scan in options.test.ts, where every
// other entry is evidence that a RENDERER reads a key. It needed a paragraph explaining
// why it did not mean what its neighbours meant. A consumer that wants a title already
// holds the definition and can join on the id; the scan goes back to meaning one thing.
export interface DefinitionOptionIssue extends Omit<OptionIssue, 'widgetType'> {
  // The stored widget id: a built-in type, or an extension's namespaced id.
  widgetType: string;
  widgetId: string;
}

// A definition as this module reads it: only the widget list matters, so the fixture
// tests and the console's in-flight editor state both satisfy it without either having
// to be a fully parsed DashboardDefinition.
type WidgetCarrier = Pick<DashboardDefinition, 'widgets' | 'states'>;

// validateDefinitionOptions reports every option issue on the board, in widget order.
// An empty result means every widget's bag is one the renderer honors in full.
//
// A placeholder for a widget type this build does not know reports nothing: it carries
// no options of its own (its stored object is kept verbatim, options and all), and this
// build has no schema to judge a newer widget's options against.
//
// `options.catalog` is the host's widget catalog (registry.catalog): an extension widget is
// judged against ITS registered schema. Omitted = the built-ins only, so a board carrying an
// extension widget must be validated with the catalog it was parsed with.
export interface DefinitionValidationOptions {
  catalog?: WidgetCatalog;
}

export function validateDefinitionOptions(
  definition: WidgetCarrier,
  options: DefinitionValidationOptions = {},
): DefinitionOptionIssue[] {
  return dashboardWidgets(definition).flatMap((widget) => {
    if (widget.type === UNKNOWN_WIDGET_TYPE) return [];
    const type = widget.type;
    const descriptor = descriptorFor(type, options.catalog);
    return validateOptions(descriptor.options, widget.options, {
      constraints: descriptor.constraints,
      label: type,
    }).map(({ key, code, message }) => ({ widgetType: type, key, code, message, widgetId: widget.id }));
  });
}

// The schema a recognized widget is judged against comes from the built-in CATALOG — the
// same descriptors a registry holds — rather than from a by-type table, so this gate is the
// live consumer of the registry's data. Every built-in type is in the catalog by
// construction (builtin-registry.test.ts), so a miss is a defect to surface, not a widget
// to skip.
//
// A catalog the host supplies is consulted first (an extension lives only there); a built-in
// the supplied catalog omits falls back to the built-in descriptor, since its schema is the
// same everywhere. An id neither holds is a defect — the board was parsed against a catalog
// other than the one it is validated with — so it throws rather than skipping the widget.
function descriptorFor(type: string, catalog: WidgetCatalog | undefined): WidgetDescriptor {
  const descriptor = catalog?.get(type) ?? builtinWidgetCatalog.get(type);
  if (!descriptor) {
    throw new Error(`no widget descriptor for "${type}"; validate with the catalog the definition was parsed with`);
  }
  return descriptor;
}

// stripUnknownOptions removes every option key no widget of that type reads, leaving
// everything else untouched.
//
// 🔴 IT EXISTS BECAUSE 'unknown' IS THE ONE ISSUE CODE AN AUTHOR CANNOT FIX IN THE UI.
// This is the canonical statement of that reasoning; the call sites point here.
// Every other code sits on a DECLARED key, so the config panel renders a control for it
// and the author edits or clears it. An unknown key is by definition one the panel has
// no control for — and the panel preserves the bag it did not write (it spreads
// `widget.options` on every edit), so the key survives every subsequent change. Without
// this, a publish gate that treats 'unknown' as fatal is a dead end: a dashboard that
// acquired a leftover key — from a version predating an option rename, or from a
// producer other than the console — could never be published again through the UI.
//
// Returns the SAME object when there is nothing to strip, so a caller can detect a
// no-op with `next === before`.
//
// 🔴 THE OBVIOUS REASON TO WANT THIS IS NOT THE REAL ONE, and the first version of this
// comment gave the wrong one: it claimed a fresh-but-equal object would read as an
// unsaved edit. It would not — the console's isDirty compares SERIALIZATIONS
// (dashboards/src/definition.ts), so an equal-but-new object is not dirty. What the
// identity actually buys is smaller and still worth having: the caller can tell "there
// was nothing to remove" from "I removed something" without diffing, and it avoids a
// state write that would re-render the editor for no change.
export function stripUnknownOptions<T extends WidgetCarrier>(definition: T, options: DefinitionValidationOptions = {}): T {
  let changed = false;
  const strip = (widget: WidgetInstance) => {
    const stripped = stripUnknownWidgetOptions(widget, options.catalog);
    if (stripped !== widget) changed = true;
    return stripped;
  };
  const widgets = definition.widgets.map(strip);
  const states = definition.states?.map((state) => ({ ...state, widgets: state.widgets.map(strip) }));
  return changed ? { ...definition, widgets, ...(states ? { states } : {}) } : definition;
}

function stripUnknownWidgetOptions(widget: WidgetInstance, catalog: WidgetCatalog | undefined): WidgetInstance {
  // A placeholder for an unknown widget type carries no options (they stay in its raw
  // object, which is never rewritten), so it returns here unchanged.
  const bag = widget.options;
  if (!bag) return widget;
  const specs = descriptorFor(widget.type, catalog).options;
  // hasOwnProperty.call, not `in` — see validateWidgetOptions: every specs table
  // inherits Object.prototype, so `in` would report '__proto__' and 'constructor' as
  // declared and leave exactly the keys a JSON.parse'd definition can smuggle in.
  const keys = Object.keys(bag);
  const kept = keys.filter((key) => Object.prototype.hasOwnProperty.call(specs, key));
  if (kept.length === keys.length) return widget;
  const options: Record<string, unknown> = {};
  for (const key of kept) options[key] = bag[key];
  return { ...widget, options };
}
