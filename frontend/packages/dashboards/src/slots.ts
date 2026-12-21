// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Slot authoring transforms (ADR-039). A dashboard is a reusable template: every
// widget references a named slot, and each slot carries a default entity binding.
// These pure (React/DOM-free, unit-tested) helpers convert a dashboard's concrete
// device/anchor selectors into that model and drive the editor's rebind/prune. The
// authoring UX stays "pick a device/anchor"; the storage becomes slot-based, and
// identical bindings collapse into ONE shared slot (dedup) — so a host manifest
// binds each real entity once, and CompositeWidget-style sharing falls out for free.

import { canScopeSlot } from './definition';
import { dashboardWidgets } from './dashboard-states';
import {
  UNKNOWN_WIDGET_TYPE,
  type AnchorTarget,
  type DashboardDefinition,
  type DatasourceSelector,
  type LocationSelection,
  type SlotBinding,
  type SlotDefinition,
  type SlotCandidates,
  type SlotScope,
  type WidgetInstance,
} from './types';

// slotSelector builds the slot selector these transforms write, carrying the SERIES the
// widget reads (measurement names, and the location series when one is named) while the
// ENTITY moves onto the slot.
//
// The location key is omitted when absent rather than written as undefined, so a
// measurement-only widget serializes exactly as it did before the location channel
// existed — a migration must not make every stored dashboard dirty.
function slotSelector(
  slot: string,
  measurements: string[],
  location: LocationSelection | undefined,
): DatasourceSelector {
  return location
    ? { kind: 'slot', slot, measurements, location }
    : { kind: 'slot', slot, measurements };
}

// sameBinding — value equality of two entity bindings (drives dedup).
export function sameBinding(a: SlotBinding | undefined, b: SlotBinding | undefined): boolean {
  if (!a || !b) return a === b;
  if (a.kind === 'device' && b.kind === 'device') return a.deviceToken === b.deviceToken;
  if (a.kind === 'anchor' && b.kind === 'anchor') {
    return (
      a.anchor.relationship === b.anchor.relationship &&
      a.anchor.targetType === b.anchor.targetType &&
      a.anchor.targetToken === b.anchor.targetToken
    );
  }
  return false;
}

// bindingLabel — a readable slot label (the bound entity's token).
function bindingLabel(b: SlotBinding): string {
  return b.kind === 'device' ? b.deviceToken : b.anchor.targetToken;
}

// nextSlotName — the lowest unused `slot-N` name in a slots map.
export function nextSlotName(slots: Record<string, SlotDefinition>): string {
  let n = 1;
  while (slots[`slot-${n}`]) n += 1;
  return `slot-${n}`;
}

// bindingOfSelector — the entity binding a concrete device/anchor selector names
// (measurements are dropped — a binding is the entity only). undefined for a device
// selector with no token, or a non-concrete selector.
function bindingOfSelector(ds: DatasourceSelector | undefined): SlotBinding | undefined {
  if (ds?.kind === 'device') return ds.deviceToken ? { kind: 'device', deviceToken: ds.deviceToken } : undefined;
  // Guard an empty target token (symmetric with device): a token-less anchor names no
  // entity, so it can't be a binding — and parseSlotBinding would drop it, so slotting it
  // would silently lose the relationship/targetType on reload.
  if (ds?.kind === 'anchor') {
    return ds.anchor.targetToken ? { kind: 'anchor', anchor: ds.anchor } : undefined;
  }
  return undefined;
}

// findOrAddSlot returns the name of the slot bound to `binding`, creating one (in
// the passed, freshly-copied map) when none exists. Dedup lives here. It only reuses a
// PLAIN (unscoped) slot: a scoped slot follows a parent, so folding a plain widget onto
// one that merely shares the same default binding would silently give the widget cascade
// behavior it never asked for. The migration/authoring path only ever mints plain slots.
function findOrAddSlot(slots: Record<string, SlotDefinition>, binding: SlotBinding): string {
  const existing = Object.keys(slots).find((k) => !slots[k].scope && sameBinding(slots[k].defaultBinding, binding));
  if (existing) return existing;
  const name = nextSlotName(slots);
  slots[name] = { type: binding.kind, label: bindingLabel(binding), defaultBinding: binding };
  return name;
}

// migrateToSlots rewrites every widget's concrete device/anchor selector into a slot
// selector (default-bound to that entity), deduping identical bindings into one
// shared slot. Idempotent: slot selectors (and slot-free widgets) pass through
// untouched, so re-running is a no-op. This is the decisive pre-GA cutover applied
// when the console loads a dashboard.
export function migrateToSlots(def: DashboardDefinition): DashboardDefinition {
  const slots: Record<string, SlotDefinition> = { ...(def.slots ?? {}) };
  let changed = false;
  const migrate = (w: WidgetInstance): WidgetInstance => {
    const ds = w.datasource;
    // Leave an anchor that carries a Phase-2 `aggregation` as a concrete selector: the
    // slot model has no aggregation field, so slotting it would drop that (reserved)
    // config. It coexists fine — the Hub resolves concrete anchors too. (Editing such a
    // widget in the panel still drops aggregation, but that's an explicit action.)
    if (ds?.kind === 'anchor' && ds.aggregation) return w;
    const binding = bindingOfSelector(ds);
    if (!binding || !ds) return w;
    changed = true;
    const slot = findOrAddSlot(slots, binding);
    // The location series moves across with the measurement names: it says WHICH SERIES
    // the widget reads, and slotting changes only WHICH ENTITY it reads them from.
    // Dropping it here would silently blank every map on the board at load time.
    return { ...w, datasource: slotSelector(slot, ds.measurements, ds.location) };
  };
  const widgets = def.widgets.map(migrate);
  const states = def.states?.map((state) => ({ ...state, widgets: state.widgets.map(migrate) }));
  // Return the SAME reference (no spurious `slots:{}`) when nothing migrated, so the
  // early-out is a true no-op and the result round-trips byte-identically.
  if (!changed) return def;
  return { ...def, widgets, slots, ...(states ? { states } : {}) };
}

// bindWidgetSlot points a widget at the slot for `binding` (creating/reusing it,
// deduped) with the given measurement names — the editor's rebind + measurements
// operation. Picking a NEW entity forks a fresh slot, leaving other widgets' slots
// alone. A measurements-only edit (binding unchanged) KEEPS the widget's own slot even
// when another slot shares the binding — so a distinct slot the host may override
// separately (I-3 templates) isn't silently collapsed away.
// `location` names the location series the widget reads, when it reads one. It is a
// parameter rather than something preserved from the widget's current selector for the
// same reason `measurements` is: the caller (the config panel) is the one that knows
// which series the widget wants, and a map widget's FIRST datasource has no previous
// selector to preserve it from.
export function bindWidgetSlot(
  def: DashboardDefinition,
  widgetId: string,
  binding: SlotBinding,
  measurements: string[],
  location?: LocationSelection,
): DashboardDefinition {
  const slots: Record<string, SlotDefinition> = { ...(def.slots ?? {}) };
  const current = def.widgets.find((w) => w.id === widgetId)?.datasource;
  const currentSlot = current?.kind === 'slot' ? current.slot : undefined;
  const currentDef = currentSlot ? slots[currentSlot] : undefined;
  // Keep the widget's own slot when it is SCOPED (a context slot the cascade drives —
  // never silently rehome it onto a plain slot) or when the binding is unchanged;
  // otherwise fork/reuse a plain slot for the new entity.
  const slot =
    currentSlot && currentDef && (currentDef.scope || sameBinding(currentDef.defaultBinding, binding))
      ? currentSlot
      : findOrAddSlot(slots, binding);
  const widgets = def.widgets.map((w) =>
    // A placeholder for an unknown widget type binds nothing this build can see, so it is
    // never given a datasource here: its bindings live in its raw object.
    w.id === widgetId && w.type !== UNKNOWN_WIDGET_TYPE ? { ...w, datasource: slotSelector(slot, measurements, location) } : w,
  );
  return { ...def, widgets, slots };
}

// clearWidgetDatasource drops a widget's datasource (the "None" data source). Prune
// afterwards to reclaim a now-orphaned slot.
export function clearWidgetDatasource(def: DashboardDefinition, widgetId: string): DashboardDefinition {
  const widgets = def.widgets.map((w) => {
    if (w.id !== widgetId) return w;
    const { datasource: _drop, ...rest } = w;
    return rest;
  });
  return { ...def, widgets };
}

// collectRawSlotReferences adds every slot name a raw (unparsed) widget object names,
// in the two shapes this release knows a slot reference by — a slot selector
// `{kind:'slot', slot}` and a `selectionTarget` — at any depth. Over-counting keeps an
// unused slot, which is harmless; under-counting deletes a newer widget's binding. The
// depth bound only guards against a hand-built cyclic object (parsed JSON has none).
const RAW_SLOT_SCAN_DEPTH = 32;
function collectRawSlotReferences(value: unknown, used: Set<string>, depth: number): void {
  if (depth > RAW_SLOT_SCAN_DEPTH || typeof value !== 'object' || value === null) return;
  if (Array.isArray(value)) {
    for (const item of value) collectRawSlotReferences(item, used, depth + 1);
    return;
  }
  const rec = value as Record<string, unknown>;
  if (rec.kind === 'slot' && typeof rec.slot === 'string' && rec.slot.length > 0) used.add(rec.slot);
  if (typeof rec.selectionTarget === 'string' && rec.selectionTarget.length > 0) used.add(rec.selectionTarget);
  for (const child of Object.values(rec)) collectRawSlotReferences(child, used, depth + 1);
}

// The settings a recognized record carries that this release does not own are kept beside it
// under this symbol (see ./definition) and written back on save. A newer release's setting there
// can name a slot, so those count as uses too, exactly as an unknown widget's raw object does.
const RAW_FIELDS = Symbol.for('@devicechain/dashboards/rawFields');
function collectPreservedSlotReferences(record: unknown, used: Set<string>): void {
  if (typeof record !== 'object' || record === null) return;
  collectRawSlotReferences((record as { [RAW_FIELDS]?: unknown })[RAW_FIELDS], used, 0);
}

// pruneSlots removes slots no widget references, and omits the `slots` key entirely
// when none remain (so a dashboard that loses its last slot serializes clean).
export function pruneSlots(def: DashboardDefinition): DashboardDefinition {
  if (!def.slots) return def;
  const defSlots = def.slots;
  const used = new Set<string>();
  collectPreservedSlotReferences(def, used);
  collectPreservedSlotReferences(def.canvas, used);
  for (const state of def.states ?? []) {
    if (state.deviceSlot) used.add(state.deviceSlot);
    collectPreservedSlotReferences(state, used);
  }
  for (const w of dashboardWidgets(def)) {
    collectPreservedSlotReferences(w, used);
    collectPreservedSlotReferences((w as { widget?: unknown }).widget, used);
    if (w.datasource?.kind === 'slot') used.add(w.datasource.slot);
    // A widget can also REFERENCE a slot without binding it: a context/entity-selector's
    // (and an alarm-table drill's) `options.selectionTarget` names the slot it re-points.
    // Miss it and deleting the data widget that binds that slot would prune it out from
    // under the selector — a silent "No options". Count it as a use.
    const target = w.options?.selectionTarget;
    if (typeof target === 'string' && target.length > 0) used.add(target);
    // A widget of a type this build does not know uses slots this build cannot see in
    // its parsed fields: they are inside its raw object, possibly nested (a container's
    // children). Pruning them would make the next save delete the newer widget's slots
    // out from under it, so every slot the raw object names counts as a use.
    if (w.raw) collectRawSlotReferences(w.raw, used, 0);
  }
  // Close `used` over scope.parent: a context-only parent slot (e.g. a root 'building'
  // that no widget binds directly but a scoped child depends on) must be kept, or the
  // child dangles and the cascade loses its top-level context. Walk each used slot's
  // ancestor chain (guarded against a hand-edited cycle) adding every parent.
  for (const start of [...used]) {
    let cur: string | undefined = start;
    const guard = new Set<string>();
    while (cur && Object.prototype.hasOwnProperty.call(defSlots, cur) && !guard.has(cur)) {
      guard.add(cur);
      const parent: string | undefined = defSlots[cur].scope?.parent;
      if (parent) used.add(parent);
      cur = parent;
    }
  }
  const slots: Record<string, SlotDefinition> = {};
  for (const [name, slot] of Object.entries(def.slots)) if (used.has(name)) slots[name] = slot;
  if (def.inventorySlot && !used.has(def.inventorySlot)) {
    const { inventorySlot: _drop, ...rest } = def;
    def = rest;
  }
  if (Object.keys(slots).length === 0) {
    const { slots: _drop, ...rest } = def;
    return rest;
  }
  return { ...def, slots };
}

// anchorSlotNames lists the dashboard's anchor-typed slots — the candidate PARENTS a
// scoped slot may attach to (an editor's parent picker), and the slots a root context-
// selector can target. Empty when the dashboard has no slots.
export function anchorSlotNames(def: DashboardDefinition): string[] {
  const slots = def.slots ?? {};
  return Object.keys(slots).filter((name) => slots[name].type === 'anchor');
}

// setSlotScope makes `slotName` scoped to a parent (the context hierarchy) or, with
// `scope` undefined, clears its scope back to a root context — the editor's scope-authoring
// transform. It is a no-op when the slot doesn't exist, or when the proposed scope is
// invalid (canScopeSlot: parent missing/non-anchor/self/cycle) — degrade, never write a
// scope the loader would drop on reload. Prototype-free (operates on the parsed slots map).
export function setSlotScope(
  def: DashboardDefinition,
  slotName: string,
  scope: SlotScope | undefined,
): DashboardDefinition {
  if (scope && def.states?.some((state) => state.deviceSlot === slotName)) return def;
  if (!def.slots || !Object.prototype.hasOwnProperty.call(def.slots, slotName)) return def;
  const slots: Record<string, SlotDefinition> = { ...def.slots };
  const current = slots[slotName];
  if (!scope) {
    if (!current.scope) return def; // already root — no-op (keeps the reference stable)
    const { scope: _drop, ...rest } = current;
    slots[slotName] = rest;
    return { ...def, slots };
  }
  if (!canScopeSlot(slots, slotName, scope.parent)) return def;
  const { boardPicker: _drop, ...rest } = current;
  slots[slotName] = { ...rest, scope: { parent: scope.parent, strategy: scope.strategy } };
  return { ...setInventorySlot(def, slotName, false), slots };
}

/** Attach the inventory browser to one root device slot. */
export function setInventorySlot(def: DashboardDefinition, slotName: string, enabled: boolean): DashboardDefinition {
  if (!enabled) {
    if (def.inventorySlot !== slotName) return def;
    const { inventorySlot: _drop, ...rest } = def;
    return rest;
  }
  const slot = def.slots && Object.prototype.hasOwnProperty.call(def.slots, slotName) ? def.slots[slotName] : undefined;
  if (slot?.type !== 'device' || slot.scope || def.inventorySlot === slotName) return def;
  return { ...def, inventorySlot: slotName };
}

export function setBoardPicker(def: DashboardDefinition, slotName: string, enabled: boolean): DashboardDefinition {
  const current = def.slots && Object.prototype.hasOwnProperty.call(def.slots, slotName) ? def.slots[slotName] : undefined;
  if (!current || current.type !== 'device' || current.scope || !!current.boardPicker === enabled) return def;
  const { boardPicker: _drop, ...rest } = current;
  const slot = enabled ? { ...rest, boardPicker: true } : rest;
  return { ...def, slots: { ...def.slots, [slotName]: slot } };
}

// setSlotCandidates sets (or, with undefined/empty, clears) the picker type filter of a ROOT
// slot - the area type or asset type an anchor slot's picker lists, or the device type a device
// slot's does. Only the field that fits the slot's kind is kept. A no-op when the slot does not
// exist or is scoped (a scoped slot's options are its parent's members, which no type
// filter applies to), so the editor can never write a field the loader would ignore.
export function setSlotCandidates(
  def: DashboardDefinition,
  slotName: string,
  candidates: SlotCandidates | undefined,
): DashboardDefinition {
  if (!def.slots || !Object.prototype.hasOwnProperty.call(def.slots, slotName)) return def;
  const current = def.slots[slotName];
  if (current.scope) return def;
  const next: SlotCandidates = {};
  if (current.type === 'anchor') {
    if (candidates?.areaType) next.areaType = candidates.areaType;
    if (candidates?.assetType) next.assetType = candidates.assetType;
  } else if (candidates?.deviceType) {
    next.deviceType = candidates.deviceType;
  }
  // A filter that names only a field the slot's kind cannot use is a no-op, not a silent clear.
  const asked = !!(candidates?.areaType || candidates?.assetType || candidates?.deviceType);
  if (asked && !next.areaType && !next.assetType && !next.deviceType) return def;
  const { candidates: _drop, ...rest } = current;
  const slot: SlotDefinition = next.areaType || next.assetType || next.deviceType ? { ...rest, candidates: next } : rest;
  return { ...def, slots: { ...def.slots, [slotName]: slot } };
}

// widgetBinding resolves a widget's effective entity binding for the editor: a slot
// widget's default binding, or a (pre-migration) concrete selector's entity.
export function widgetBinding(def: DashboardDefinition, widget: WidgetInstance): SlotBinding | undefined {
  const ds = widget.datasource;
  if (ds?.kind === 'slot') return def.slots?.[ds.slot]?.defaultBinding;
  return bindingOfSelector(ds);
}

// widgetSlotName is the slot a widget references, if any (for an editor hint).
export function widgetSlotName(widget: WidgetInstance): string | undefined {
  return widget.datasource?.kind === 'slot' ? widget.datasource.slot : undefined;
}

// A concrete device/anchor selector — what the config panel edits (slot-agnostic).
// Rebuilt into slot storage by the workspace via bindWidgetSlot.
export type ConcreteSelector =
  | { kind: 'device'; deviceToken: string; measurements: string[]; location?: LocationSelection }
  | { kind: 'anchor'; anchor: AnchorTarget; measurements: string[]; location?: LocationSelection };

// resolveConcrete gives the config panel a slot-free view of a widget's data source:
// the bound entity + the series the widget reads (measurement names, and the location
// series when it names one), or undefined when unbound.
//
// 🔴 A SELECTOR THE AUTHOR IS STILL FILLING IN IS RETURNED AS IT STANDS. Choosing the Device
// kind stores `{kind:'device', deviceToken:''}` on the widget (the workspace keeps a partial
// selector concrete rather than slotting it -- see applyDatasource). It names no entity, so
// it has no binding; but the panel renders from THIS value, and answering undefined for it
// snapped the Kind control straight back to "None" and never showed the device picker, so a
// device could not be chosen at all.
export function resolveConcrete(
  def: DashboardDefinition,
  widget: WidgetInstance,
): ConcreteSelector | undefined {
  const binding = widgetBinding(def, widget);
  const measurements = widget.datasource?.measurements ?? [];
  const location = widget.datasource?.location;
  const base = location ? { measurements, location } : { measurements };
  if (!binding) {
    const ds = widget.datasource;
    if (ds?.kind === 'device') return { kind: 'device', deviceToken: ds.deviceToken, ...base };
    if (ds?.kind === 'anchor') return { kind: 'anchor', anchor: ds.anchor, ...base };
    return undefined;
  }
  return binding.kind === 'device'
    ? { kind: 'device', deviceToken: binding.deviceToken, ...base }
    : { kind: 'anchor', anchor: binding.anchor, ...base };
}
