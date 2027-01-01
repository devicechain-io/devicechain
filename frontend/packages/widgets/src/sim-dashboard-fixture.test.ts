// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// This test reads fixtures off disk, so it needs the Node typings. See the note in
// options.test.ts — the reference is program-wide, not file-scoped.
/// <reference types="node" />

import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  parseDashboardDefinition,
  UNKNOWN_WIDGET_TYPE,
  WIDGET_TYPES,
  type ResolvedWidgetInstance,
  type WidgetType,
} from '@devicechain/dashboards';
import { createWidgetRegistry } from '@devicechain/widget-sdk';
import { describe, expect, it } from 'vitest';

import { validateDefinitionOptions } from './definition-options';
import { builtinWidgetDefinitions } from './builtin-registry';
import { fleetHeatmapWidget, flowDiagramWidget } from './widgets/distribution-registration';

// The two widgets of the campus water board that every host registers beside the built-ins.
const catalog = createWidgetRegistry([...builtinWidgetDefinitions, fleetHeatmapWidget, flowDiagramWidget]).catalog;

// ---- The cross-workspace gate --------------------------------------------------
//
// The sim scenarios author their dashboards in Go and this package renders them. Neither side can check the other: Go cannot run the parser, and TypeScript
// cannot run the builders. They meet at a committed fixture — Go writes exactly what
// Provision publishes (and a Go test fails if it goes stale), and this holds that
// document to the real parser and the real option schemas.
//
// 🔴 "It parses" is nearly worthless on its own, which is the whole reason this file
// is longer than that. parseDashboardDefinition throws on only three things — a
// non-array `widgets`, a widget with no `type`, and a missing `layout.base` — and
// degrades everything else silently. That includes a widget type it does not know,
// which it keeps as a placeholder for a newer viewer, so a misspelled type in a Go
// builder would parse cleanly; parsed() below refuses any placeholder instead. Likewise
// a malformed datasource is dropped to undefined, a wrong-typed option is read back as
// the default, and a schemaVersion mismatch is never rejected. A board of ten legal type strings in layout boxes, bound to nothing and
// configured with nothing, parses perfectly. So every check below is about what
// SURVIVED the parse, not about whether it threw.

const FIXTURES = join(dirname(fileURLToPath(import.meta.url)), '..', '..', '..', 'testdata', 'sim-dashboards');

const GALLERY = 'wl-gallery';
const STRESS = 'wl-stress';
const BUILDINGPULSE = 'bp-dashboard';
const SITEPULSE = 'sp-dashboard';
const SITEPULSE_TRUCK = 'sp-haul-truck';
// Towerpulse's operator board and its twin opened on the annex. Both are covered generically (parse,
// option schemas, widget types) by the per-board block below, which walks the directory; neither
// has a pathology of its own, so they need nothing more than that.
const TOWERPULSE = 'tp-dashboard';
const TOWERPULSE_ANNEX = 'tp-annex-dashboard';
// Harborpulse's operator board and the Quayside Lofts owner's. Like towerpulse's, both are covered
// by the generic per-board block and have no pathology of their own.
const HARBORPULSE = 'hp-dashboard';
const HARBORPULSE_LOFTS = 'hp-lofts-dashboard';
// Officepulse's smart-office board. The generic per-board block covers it; the block at the end of
// this file holds the options that make it that board.
const OFFICEPULSE = 'op-dashboard';
const CAMPUSPULSE = 'cp-dashboard';
const CAMPUS_WATER = 'cp-water';
const CAMPUS_NIGHT_DESK = 'cp-night-desk';

// Every fixture on disk. The per-board block below walks THIS list rather than a
// hand-written one, so a board added by any scenario is covered by every generic
// assertion the moment its fixture lands — which is the whole reason buildingpulse's
// options were checked by nothing while a comment claimed the sim's boards were gated.
function fixtureTokens(): string[] {
  return readdirSync(FIXTURES)
    .filter((name) => name.endsWith('.json'))
    .map((name) => name.slice(0, -'.json'.length))
    .sort();
}

function raw(token: string): Record<string, unknown> {
  return JSON.parse(readFileSync(join(FIXTURES, `${token}.json`), 'utf8')) as Record<string, unknown>;
}

// The sim boards are built against THIS release's widget set, so every widget must be
// a type this build renders. A placeholder here is a misspelled or unregistered type
// in a Go builder, and it fails every test that reads the board, not one.
function parsed(token: string) {
  const def = parseDashboardDefinition(raw(token), { catalog });
  const widgets: ResolvedWidgetInstance[] = [];
  for (const widget of def.widgets) {
    if (widget.type === UNKNOWN_WIDGET_TYPE) {
      throw new Error(`${token}: ${widget.id} has a widget type this build does not know: ${JSON.stringify(widget.raw.type)}`);
    }
    widgets.push(widget);
  }
  return { ...def, widgets };
}

// The pathological axes each widget type can show as a BOARD PLACEMENT.
//
// Coverage is asserted on the gallery, never on the stress board: a command-button's
// pathology is that the ack never arrives and an entity-selector's is an empty
// candidate set — neither is a second layout box, so requiring all ten on the stress
// board would accrete placements nominal in all but location. Instead each type
// declares whether it has such an axis, and the stress board is held to THAT.
const PATHOLOGICAL_AXES = {
  'timeseries-chart': 'a spike that blows the axis, and a series that stops',
  'latest-card': 'an unrounded float at full width',
  gauge: 'a value outside the scale, so the needle pins',
  table: 'rows that appear and disappear as metrics are dropped',
  label: 'text far longer than its box, which the frame clips',
  image: 'a source that cannot decode',
  'linear-gauge': 'a value outside the scale, so the fill pins and the readout is marked',
  'level-gauge': 'a value outside the scale, so the liquid pins and the readout is marked',
  compass: 'headings outside 0 to 360, which fold onto the dial rather than sweeping past it',
  'progress-ring': 'a value outside the scale, so the ring pins and the readout is marked',
  'stat-card': 'a spike ten times past the top, which the maximum reports and the average would hide',
} as const satisfies Partial<Record<WidgetType, string>>;

describe('the sim dashboard fixtures', () => {
  // 🔴 The fixture directory and the boards this file tests must be the same set.
  //
  // The tokens below are read by NAME, so a renamed dashboard leaves its old fixture
  // on disk and every assertion here goes on passing about a board that no longer
  // exists, while the real one is parsed by nothing. The Go side asserts the same
  // equality against the manifest; this end catches the case where a fixture is
  // present and simply has no test.
  // 🔑 This list is NOT what gives a board coverage — the per-board block walks the
  // directory, so a new fixture is covered generically without touching this file. It
  // exists so a new board's ARRIVAL is a decision: someone has to look and say whether
  // it needs assertions of its own, the way the gallery and stress board do. That is its
  // ONLY job — a renamed or orphaned fixture is already caught twice over, by the Go
  // side's manifest/disk equality and by the named tests below failing to read a file
  // that moved.
  it('are exactly the boards this file knows about', () => {
    expect(fixtureTokens()).toEqual(['ap-dashboard', BUILDINGPULSE, CAMPUSPULSE, CAMPUS_WATER, CAMPUS_NIGHT_DESK, GALLERY, HARBORPULSE, HARBORPULSE_LOFTS, OFFICEPULSE, SITEPULSE, SITEPULSE_TRUCK, STRESS, TOWERPULSE, TOWERPULSE_ANNEX].sort());
  });

  it('parse without throwing', () => {
    for (const token of fixtureTokens()) {
      expect(() => parsed(token), `${token} does not parse`).not.toThrow();
    }
  });

  // The gallery is the catalog, so it must carry every widget type there is. The Go
  // side asserts this too, off the same WIDGET_TYPES list; holding it on both sides
  // means a widget added without a placement fails in the lane that added it AND
  // here, where the real parser has confirmed the placement actually survives.
  it('give the gallery a surviving instance of every widget type', () => {
    const present = new Set(parsed(GALLERY).widgets.map((w) => w.type));
    for (const type of WIDGET_TYPES) {
      expect(present, `the gallery has no surviving ${type} widget`).toContain(type);
    }
  });

  // 🔴 Pinned to the board's DESIGN, not to the fixture's own value.
  //
  // The per-board scope check reads what the fixture declares, so deleting a scope
  // deletes the expectation with it and the check passes over a flattened hierarchy.
  // The gallery is built around a context cascade — an anchor slot a root selector
  // re-points, and a device slot scoped to it that follows — and without the scope
  // the child selector offers every device in the tenant instead of the zone's
  // members, which is a working-looking widget demonstrating the opposite of the
  // feature it exists to show.
  it('give the gallery a scoped context hierarchy', () => {
    const slots = parsed(GALLERY).slots ?? {};
    const anchors = Object.entries(slots).filter(([, slot]) => slot.type === 'anchor');
    expect(anchors.length, 'the gallery declares no anchor slot, so there is no root context').toBe(1);

    const scoped = Object.entries(slots).filter(([, slot]) => slot.scope !== undefined);
    expect(scoped.length, 'no gallery slot is scoped to another, so the cascade is flat and a ' +
      'root rebind fans out to nothing').toBeGreaterThan(0);

    const [anchorName] = anchors[0];
    for (const [name, slot] of scoped) {
      expect(slot.type, `scoped slot ${name} is not a device slot`).toBe('device');
      expect(slot.scope?.parent, `scoped slot ${name} does not hang off the anchor`).toBe(anchorName);
    }
  });

  it('put nothing on the stress board that has no pathological axis', () => {
    for (const widget of parsed(STRESS).widgets) {
      expect(
        Object.keys(PATHOLOGICAL_AXES),
        `${widget.type} is on the stress board but declares no pathological axis, so its ` +
          `placement is nominal in all but location`,
      ).toContain(widget.type);
    }
  });

  it('show every declared pathological axis somewhere on the stress board', () => {
    // A declared axis nothing displays is indistinguishable from one that does not
    // exist — the same failure as a generated pathology bound to no widget.
    const present = new Set(parsed(STRESS).widgets.map((w) => w.type));
    for (const type of Object.keys(PATHOLOGICAL_AXES)) {
      expect(present, `${type} declares a pathological axis that no stress widget shows`).toContain(type);
    }
  });
});

// ---- What survived the parse ---------------------------------------------------

describe('the parsed sim boards', () => {
  for (const token of fixtureTokens()) {
    describe(token, () => {
      it('keeps every widget the fixture declares', () => {
        const before = (raw(token).widgets as unknown[]).length;
        expect(before).toBeGreaterThan(0);
        expect(parsed(token).widgets).toHaveLength(before);
      });

      it('declares the schema version this package is written for', () => {
        // Pinned to the CONSTANT, not to the fixture's own value. Comparing parsed
        // against raw only proves the parser preserved whatever it was given —
        // mutate the fixture and both sides move together, so the check passes for a
        // document written to a schema this package does not implement. The parser
        // never rejects a mismatch (it defaults the field), so nothing else would
        // notice until a future schema change reinterpreted the whole document.
        const version = token === CAMPUS_WATER ? 5 : 3; // 5: a board with pages of its own
        expect(parsed(token).schemaVersion).toBe(version);
        expect(raw(token).schemaVersion, 'the fixture omits schemaVersion, so the parser ' +
          'defaulted it and the assertion above proved nothing').toBe(version);
      });

      // The one the parser degrades most quietly: parseDatasource drops a malformed
      // selector to undefined, so a widget keeps its frame, its title and its layout
      // and binds to nothing at all.
      it('keeps every datasource, still pointing at a declared slot', () => {
        const definition = parsed(token);
        const declared = new Set(Object.keys(definition.slots ?? {}));
        const authored = new Map(
          (raw(token).widgets as Array<Record<string, unknown>>)
            .filter((w) => w.datasource !== undefined)
            .map((w) => [w.id as string, w.datasource as Record<string, unknown>]),
        );
        expect(authored.size).toBeGreaterThan(0);

        for (const widget of definition.widgets) {
          const source = authored.get(widget.id);
          if (!source) continue;
          expect(widget.datasource, `${widget.id}'s datasource was dropped by the parser`).toBeDefined();
          expect(widget.datasource?.kind).toBe(source.kind);
          if (widget.datasource?.kind === 'slot') {
            expect(declared, `${widget.id} binds a slot the board does not declare`).toContain(
              widget.datasource.slot,
            );
          }
          // The SELECTOR — the part that decides what the widget actually shows.
          // stringArrayAt coerces anything non-array to [], which the hub reads as
          // "every measurement", so a mangled list widens the subscription instead
          // of breaking it. Checking kind and slot alone leaves that invisible.
          expect(
            widget.datasource && 'measurements' in widget.datasource ? widget.datasource.measurements : undefined,
            `${widget.id}'s measurement selector did not survive the parse`,
          ).toEqual(source.measurements);
        }
      });

      it('round-trips every option the fixture authored', () => {
        // Options are not parsed at all — they pass through opaquely — so this is
        // the check that a key was not silently lost between the two sides.
        //
        // The non-empty guard is what stops it being vacuous: with every options bag
        // stripped, `{}` equals `{}` for every widget and the test passes over a
        // board configured with nothing, which is the exact state this file exists
        // to catch.
        const authored = new Map(
          (raw(token).widgets as Array<Record<string, unknown>>).map((w) => [w.id as string, w.options ?? {}]),
        );
        const configured = [...authored.values()].filter((o) => Object.keys(o as object).length > 0);
        expect(
          configured.length,
          'no widget on this board authors any option, so the round-trip compares empty to empty',
        ).toBeGreaterThan(0);

        for (const widget of parsed(token).widgets) {
          expect(widget.options ?? {}, `${widget.id}'s options did not round-trip`).toEqual(
            authored.get(widget.id),
          );
        }
      });

      // Every widget must be configured at all. `required` covers four keys across
      // ten types, so nine of ten widgets could arrive with an empty bag and
      // validateWidgetOptions would report nothing — a board of correctly-typed
      // widgets showing defaults, which is what "configured with nothing" looks like.
      it('configures every widget it places', () => {
        for (const widget of parsed(token).widgets) {
          expect(
            Object.keys(widget.options ?? {}),
            `${widget.id} authors no options at all, so it renders entirely on defaults`,
          ).not.toHaveLength(0);
        }
      });

      // Slots are the binding layer, and parseSlotBinding drops a malformed binding
      // silently: the slot survives, the board opens, and every widget on it renders
      // an unbound placeholder. The scope is what makes the context hierarchy work,
      // and it disappears the same way.
      it('keeps every slot binding and scope the fixture declares', () => {
        const definition = parsed(token);
        const authored = raw(token).slots as Record<string, Record<string, unknown>>;
        expect(Object.keys(authored).length).toBeGreaterThan(0);

        for (const [name, slot] of Object.entries(authored)) {
          const got = definition.slots?.[name];
          expect(got, `slot ${name} did not survive the parse`).toBeDefined();
          expect(got?.type).toBe(slot.type);

          const binding = slot.defaultBinding as Record<string, unknown> | undefined;
          expect(got?.defaultBinding, `slot ${name}'s default binding was dropped`).toBeDefined();
          expect(got?.defaultBinding?.kind).toBe(binding?.kind);
          if (got?.defaultBinding?.kind === 'device') {
            expect(got.defaultBinding.deviceToken).toBe(binding?.deviceToken);
          }
          if (got?.defaultBinding?.kind === 'anchor') {
            expect(got.defaultBinding.anchor.targetToken).toBe(
              (binding?.anchor as Record<string, unknown>)?.targetToken,
            );
          }

          const scope = slot.scope as Record<string, unknown> | undefined;
          if (scope) {
            expect(got?.scope, `slot ${name}'s scope was dropped, flattening the hierarchy`).toBeDefined();
            expect(got?.scope?.parent).toBe(scope.parent);
          }
        }
      });

      // 🔑 The check the option schemas were built for, wired to something that
      // produces definitions. Every bag on the board, against the schema the renderer
      // actually reads.
      //
      // 🔴 THROUGH validateDefinitionOptions, NOT A HAND-ROLLED WALK OF THE SAME SHAPE.
      // This test wrote its own widgets.flatMap(validateWidgetOptions(...)) loop for one
      // commit, which is the reconstruction trap by the letter: the console's publish
      // gate calls that function, so a definition-level rule added to it would reach the
      // console and silently miss the sim — while a comment on the function named this
      // fixture gate as one of the two producers held to it.
      it('authors only options the widgets read, at the types they read them', () => {
        const issues = validateDefinitionOptions(parsed(token), { catalog }).map(
          (issue) => `${issue.widgetId} (${issue.widgetType}): ${issue.code} on ${issue.key} — ${issue.message}`,
        );
        expect(issues).toEqual([]);
      });

      // 🔴 A widget that loses its datasource ENTIRELY used to pass every gate in the
      // arc, because every layer shared one shape: `if (!widget.datasource) continue`.
      // A mangled selector failed; no selector object at all — strictly worse — did
      // not. Live, that widget keeps its frame, its title and its layout and binds to
      // nothing, which is the parser's most quietly degraded case.
      //
      // The check could not be a blanket requirement, because label, image and
      // entity-selector legitimately carry none. The descriptor declares the policy per widget type.
      it('gives a datasource to every widget type that binds one, and none to the rest', () => {
        for (const widget of parsed(token).widgets) {
          if (catalog.get(widget.type)!.datasource.mode !== 'none') {
            expect(
              widget.datasource,
              `${widget.id} (${widget.type}) binds no datasource; it renders its frame and ` +
                `its title over nothing at all`,
            ).toBeDefined();
          } else {
            expect(
              widget.datasource,
              `${widget.id} (${widget.type}) carries a datasource, but nothing on this widget ` +
                `reads one`,
            ).toBeUndefined();
          }
        }
      });

      it('gives a selection widget the slot it drives', () => {
        for (const widget of parsed(token).widgets) {
          if (catalog.get(widget.type)!.channel !== 'selection') continue;
          expect(widget.options?.selectionTarget, `${widget.id} drives no slot`).toBeTruthy();
        }
      });
    });
  }
});

// The annex owner is a read-only customer user who may see only the annex. Their board is built from
// what that customer may have, not the operator's board re-opened: no slot names a tower device or
// area, and no widget issues a command. (The Go side asserts the same off the builder; this holds the
// committed fixture, which is what the console renders.)
describe('the towerpulse annex board', () => {
  const def = () => parsed(TOWERPULSE_ANNEX);

  it('binds only annex devices and annex areas, never the tower or the owner customer', () => {
    for (const [name, slot] of Object.entries(def().slots ?? {})) {
      const binding = slot.defaultBinding as
        | { deviceToken?: string; anchor?: { targetType?: string; targetToken?: string } }
        | undefined;
      if (binding?.anchor) {
        expect(binding.anchor.targetType, `slot ${name} anchors on a ${binding.anchor.targetType}`).toBe('area');
        expect(binding.anchor.targetToken, `slot ${name} anchors on ${binding.anchor.targetToken}`).toMatch(/annex/);
        continue;
      }
      const token = binding?.deviceToken ?? '';
      expect(token, `slot ${name} binds ${token}`).toMatch(/annex/);
      expect(token, `slot ${name} binds ${token}`).not.toMatch(/tower/);
    }
  });

  it('limits the Building and Floor pickers to their area type', () => {
    const slots = def().slots ?? {};
    expect(slots.building?.candidates).toEqual({ areaType: 'tp-building' });
    expect(slots.floor?.candidates).toEqual({ areaType: 'tp-floor' });
  });

  it('carries no command widget, so it offers a read-only member no write affordance', () => {
    for (const widget of def().widgets) {
      expect(catalog.get(widget.type)!.channel, `${widget.id} (${widget.type}) is a control (command) widget`).not.toBe('control');
      expect(widget.options?.commandName, `${widget.id} carries a command`).toBeUndefined();
    }
  });

  it('is not the operator board re-opened', () => {
    expect(def().widgets.length).toBeLessThan(parsed(TOWERPULSE).widgets.length);
  });
});

// The smart-office board is what a facilities manager opens: the options it leans on are the ones
// that make it that board, so each is held here, and the option schema that gates it is shown to fail
// on a planted defect (a gate that cannot fail is checking nothing).
describe('the officepulse board', () => {
  const def = () => parsed(OFFICEPULSE);
  const widget = (id: string) => {
    const found = def().widgets.find((w) => w.id === id);
    if (!found) throw new Error(`the officepulse board has no widget ${id}`);
    return found;
  };

  it('draws electricity and water as hourly sums beside the period before', () => {
    for (const id of ['op-energy-by-hour', 'op-water-by-hour']) {
      expect(widget(id).type).toBe('timeseries-chart');
      expect(widget(id).options).toMatchObject({
        seriesType: 'bar', bucketStatistic: 'sum', bucketResolution: '60', compareTo: 'previousPeriod',
      });
    }
  });

  it('says in words what each reading means, and lets a viewer narrow and open the alarms', () => {
    for (const id of ['op-room-temp', 'op-room-air']) {
      expect(widget(id).options?.showBandLabel, `${id} prints no band`).toBe(true);
    }
    expect(widget('op-alarms').options).toMatchObject({ viewerFilters: true, selectionTarget: 'room' });
  });

  it('opens a room from a row: a table row picks the room slot, and there is no picker to spend a row on', () => {
    expect(widget('op-rooms').options?.selectionTarget).toBe('room');
    const room = def().slots?.room;
    expect(room?.type).toBe('device');
    expect(room?.scope).toBeUndefined();
    expect(def().widgets.some((w) => w.type === 'entity-selector')).toBe(false);
  });

  it('draws one plan with a dot for every room, each reading that room', () => {
    const spots = widget('op-plan').options?.hotspots as Array<Record<string, unknown>>;
    expect(spots.length).toBe(8);
    for (const spot of spots) {
      expect(spot.deviceToken).toMatch(/^office-/);
      expect(spot.measurement).toBe('co2');
      expect(spot).toMatchObject({ labelMode: 'value', unit: 'ppm', action: 'device' });
      expect(spot.warningAt).toBeUndefined();
    }
    expect(widget('op-plan').options).toMatchObject({ selectionTarget: 'room' });
    expect((widget('op-plan').options?.thresholds as Array<Record<string, unknown>>).every((t) => t.measurement === 'co2' && t.label)).toBe(true);
  });

  it('counts the people in the building as a total over the room sensors, and reads the energy change as better when lower', () => {
    expect(widget('op-people-total').type).toBe('fleet-total');
    expect(widget('op-people-total').datasource).toMatchObject({ kind: 'fleet', target: { kind: 'deviceType' }, measurements: ['occupancy'] });
    expect(widget('op-energy-total').options?.deltaPolarity).toBe('lowerIsBetter');
  });

  it('shows no internal token as a title, and gives wide screens their own whole arrangement', () => {
    for (const w of def().widgets) {
      expect(String(w.options?.title ?? ''), w.id).not.toMatch(/\bop-|_kwh|_l\b/);
      expect(w.layout.wide, `${w.id} has no wide placement`).toBeDefined();
      expect(w.layout.laptop, `${w.id} has no laptop placement`).toBeDefined();
    }
    expect(def().canvas.breakpoints.wide).toBeGreaterThan(0);
    const rows = (bp: string) => Math.max(...def().widgets.map((w) => {
      const p = (w.layout[bp] ?? w.layout.base) as { row?: number; rows?: number };
      return (p.row ?? 0) + (p.rows ?? 0);
    }));
    expect(rows('laptop')).toBeLessThanOrEqual(13);
    expect(rows('wide')).toBeLessThanOrEqual(rows('laptop'));
    expect(rows('base')).toBeGreaterThan(rows('laptop'));
    expect(widget('op-rooms').layout.wide).not.toEqual(widget('op-rooms').layout.laptop);
  });

  // The negative control: the same gate the generic block above uses, fed the board with one
  // planted defect each, must name it.
  it('fails the option gate on an option no widget reads, and on a wrong type', () => {
    type OfficeBoard = { widgets: Array<{ id: string; options: Record<string, unknown> }> };
    const issues = (mutate: (board: OfficeBoard) => void) => {
      const board = JSON.parse(JSON.stringify(raw(OFFICEPULSE))) as OfficeBoard;
      mutate(board);
      return validateDefinitionOptions(parseDashboardDefinition(board)).map((issue) => `${issue.widgetId}:${issue.key}`);
    };
    expect(issues(() => {})).toEqual([]);
    expect(issues((b) => { b.widgets.find((w) => w.id === 'op-energy-by-hour')!.options.compareTooo = 'previousPeriod'; }))
      .toContain('op-energy-by-hour:compareTooo');
    expect(issues((b) => { b.widgets.find((w) => w.id === 'op-room-air')!.options.showBandLabel = 'yes'; }))
      .toContain('op-room-air:showBandLabel');
  });
});

describe('the campus energy board', () => {
  const def = () => parsed(CAMPUSPULSE);
  const widget = (id: string) => {
    const found = def().widgets.find((w) => w.id === id);
    if (!found) throw new Error(`the campus energy board has no widget ${id}`);
    return found;
  };

  it('totals only building demand and compares hourly electricity with the previous day', () => {
    expect(def().canvas.depth).toBe('solid');
    expect(widget('cp-demand')).toMatchObject({
      frame: { header: 'hide', elevation: 'raised' },
      type: 'fleet-total', datasource: { kind: 'fleet', target: { kind: 'deviceType', token: 'cp-building-meter' } },
    });
    expect(widget('cp-electricity').options).toMatchObject({
      seriesType: 'bar', bucketResolution: '60', bucketStatistic: 'sum', compareTo: 'previousPeriod', unit: 'kWh',
    });
    expect(widget('cp-electricity-change').options).toMatchObject({ previousPeriodDelta: true, deltaPolarity: 'lowerIsBetter' });
  });

  it('selects the same building from the plan, ranked list and alarms', () => {
    for (const id of ['cp-plan', 'cp-buildings', 'cp-alarms']) {
      expect(widget(id).options?.selectionTarget).toBe('building');
    }
    expect(widget('cp-buildings').options).toMatchObject({ sortBy: 'electric_demand', sortDescending: true });
    const spots = widget('cp-plan').options?.hotspots as Array<Record<string, unknown>>;
    expect(new Set(spots.map((spot) => spot.deviceToken)).size).toBe(8);
    for (const spot of spots) {
      expect(spot).toMatchObject({ action: 'device', measurement: 'building_status' });
      expect(spot.label).not.toMatch(/^cp-/);
    }
    expect(widget('cp-building-load').datasource).toMatchObject({
      kind: 'slot', slot: 'building', measurements: ['electric_demand', 'demand_limit'],
    });
  });

  it('fits two laptop screens and rejects a misspelled chart option', () => {
    for (const w of def().widgets) {
      expect(w.layout.wide, w.id).toBeDefined();
      for (const bp of ['base', 'wide']) {
        const p = w.layout[bp] as { row: number; rows: number };
        expect(p.row + p.rows).toBeLessThanOrEqual(16);
      }
    }
    const board = JSON.parse(JSON.stringify(raw(CAMPUSPULSE))) as {
      widgets: Array<{ id: string; options: Record<string, unknown> }>;
    };
    board.widgets.find((w) => w.id === 'cp-electricity')!.options.compareTooo = 'previousPeriod';
    expect(validateDefinitionOptions(parseDashboardDefinition(board)).map((issue) => `${issue.widgetId}:${issue.key}`))
      .toContain('cp-electricity:compareTooo');
  });
});

describe('the campus water boards', () => {
  it('open a building on its own page, beside the day before', () => {
    const def = parsed(CAMPUS_WATER);
    expect(def.canvas).toMatchObject({ depth: 'glass', fullPage: true });
    expect(def.widgets.find((w) => w.id === 'buildings')).toMatchObject({ pushState: 'building' });
    const page = def.states?.find((state) => state.id === 'building');
    expect(page?.deviceSlot).toBe('building');
    expect(page?.widgets.find((w) => w.id === 'b-hours')?.options).toMatchObject({
      seriesType: 'bar', bucketResolution: '60', compareTo: 'previousPeriod',
    });
  });

  it('play round the campus and turn to a major alarm', () => {
    const show = parsed(CAMPUS_NIGHT_DESK).broadcast;
    expect(show?.alarm).toEqual({ minimumSeverity: 'MAJOR', holdSeconds: 30 });
    expect(show?.scenes.map((scene) => scene.widgetIds)).toEqual([['plan'], ['by-building'], ['pool-flow', 'pool-now'], ['library-demand']]);
  });

  it('show each building with the water flowing into it', () => {
    for (const token of [CAMPUS_WATER, CAMPUS_NIGHT_DESK]) {
      const spots = parsed(token).widgets.find((w) => w.id === 'plan')?.options?.hotspots as Array<Record<string, unknown>>;
      expect(new Set(spots.map((spot) => spot.deviceToken)).size).toBe(8);
      for (const spot of spots) expect(spot).toMatchObject({ measurement: 'water_flow', labelMode: 'value', unit: 'L/h' });
    }
  });
});

describe('the airpulse board', () => {
  it('selects the same station to compare the last simulated day with demo limits', () => {
    const board = parsed('ap-dashboard');
    const widget = (id: string) => board.widgets.find((w) => w.id === id);
    expect(board.canvas.depth).toBe('solid');
    expect(board.slots?.station?.type).toBe('device');
    for (const id of ['ap-map', 'ap-ranking', 'ap-alarms']) {
      expect(widget(id)?.options?.selectionTarget).toBe('station');
    }
    expect(widget('ap-ranking')?.options).toMatchObject({ sortBy: 'air_score', sortDescending: true, pageSize: 12 });
    expect(widget('ap-alarms')?.options?.viewerFilters).toBe(true);
    expect(widget('ap-reporting')?.options).toMatchObject({ stat: 'count', fleetMaxAgeSeconds: 60 });
    expect(widget('ap-score')?.options).toMatchObject({ showBandLabel: true });
    expect(board.timeRange?.defaultSeconds).toBe(24 * 60);
    for (const [metric, value] of Object.entries({ ozone: 120, no2: 100, pm25: 25, pm10: 50 })) {
      const chart = widget(`ap-history-${metric}`);
      expect(chart?.datasource).toMatchObject({ kind: 'slot', slot: 'station', measurements: [metric] });
      expect(chart?.options).toMatchObject({ groupBy: 'device', unit: 'µg/m³', thresholds: [{ value }] });
      expect(chart?.options?.windowSeconds).toBeUndefined();
    }
  });
});
