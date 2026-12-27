// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Step 2 of the viewer: turn two pasted strings into something renderable.
//
// This is the whole of /dash's own logic — everything else in the app is auth, layout
// and a hub the packages own — and it lives here rather than inside the Load component
// so a test can drive the REAL path the Render button takes. Reconstructing
// `migrateToSlots(parseDashboardDefinition(JSON.parse(...)))` in a test would prove the
// parsers work, which they already do on their own side; what is untested without this
// is the sequence /dash puts them in, which is the part that IS the embed contract.
//
// Every failure is a returned VALUE, never a throw: this is the one place untrusted
// text enters the viewer, and a white screen would be a worse report than any wording.
//
// 🔴 THE FAILURES ARE CODES, NOT SENTENCES, AND THAT IS THE WHOLE POINT OF THE TYPE.
// This module used to return six English strings. They survived the console's
// localization untouched, and they would have survived it again: the i18n lint gate
// runs in `jsx-only` mode, so it sees hard-coded prose in JSX and is STRUCTURALLY BLIND
// to a string returned from a plain .ts function. Adding /dash to that lint therefore
// does not protect this file — nothing lints it. What protects it is that `LoadError`
// has no field prose can live in: a `code` from a closed set, plus a `detail` that is
// only ever a parser's own diagnostic. Rendering happens in loadErrorMessage, in the
// i18n layer, where the catalogs and the parity gate can see it.

import { GraphQLRequestError, gql, isForbiddenError } from '@devicechain/client';
import {
  migrateToSlots,
  parseBindingManifest,
  parseDashboardDefinition,
  type DashboardDefinitionError,
  type DashboardDefinition,
  type SlotBinding,
} from '@devicechain/dashboards';
import { hostWidgetRegistry, type WidgetRegistry } from '@devicechain/host-widgets';
import { preloadWidgets } from '@devicechain/widgets';

import { DASHBOARDS, PUBLISHED_DASHBOARD, type DashboardListItem } from './queries';

// A loaded, parsed dashboard ready to render: the definition plus the binding manifest
// (the host's override map) it renders against.
export interface Loaded {
  definition: DashboardDefinition;
  // The widget registry the definition was PARSED with. The viewer renders with this same
  // one: a definition parsed against one catalog and rendered against another would show an
  // extension widget as an unresolved placeholder, or the reverse.
  registry: WidgetRegistry;
  manifest: Record<string, SlotBinding>;
  // The published board's token; absent for a pasted definition, which is no board of the tenant's.
  token?: string;
}

/**
 * Why a paste failed, in a form that carries no language.
 *
 * `detail` is a caught exception's own message — a JSON syntax error or a parser
 * diagnostic. It is NOT translated and must not be: it names a position or a field in
 * the pasted document, so it is the same technical text an operator would paste into a
 * bug report, and inventing a Spanish rendering of "Unexpected token } in JSON at
 * position 41" would make it harder to search, not easier to read. It is null when the
 * thrown value was not an Error at all, which the renderer fills with a localized
 * "unexpected error" rather than with a bare "null".
 */
export type LoadError =
  | { code: 'definitionTooLarge' }
  | { code: 'definitionInvalid'; detail: string | null }
  // Saved by a newer release than this viewer: refused, never drawn at the wrong size.
  | { code: 'definitionTooNew' }
  | { code: 'manifestInvalid'; detail: string | null }
  | { code: 'manifestNotObject' }
  | { code: 'manifestDropped'; slots: string[] }
  // The fetch-by-token path. These carry no prose for the same reason the others do.
  | { code: 'dashboardNotFound' }
  | { code: 'dashboardNotPublished' }
  | { code: 'dashboardForbidden' }
  | { code: 'dashboardFetchFailed'; detail: string | null };

// Matches dashboard-management's server-side definition cap (1 MiB).
export const MAX_PASTE_BYTES = 1 << 20;

/**
 * A thrown value's own message, or null when it was not an Error. Null rather than a
 * default sentence: the default is user-facing copy and so belongs in a catalog, and
 * returning one here is exactly how this module grew its English in the first place.
 */
export function errorDetail(err: unknown): string | null {
  return err instanceof Error ? err.message : null;
}

// loadDashboard parses a pasted definition and an optional pasted binding manifest.
// The manifest it returns is the host's OVERRIDE map, not the bindings the board
// renders against: merging it over the definition's slot defaults is effectiveBindings,
// which View does, so what the user typed survives as its own thing.
//
// `registry` is the deployment's shared composition (@devicechain/host-widgets) unless a
// caller composes its own; the parse and the returned `loaded.registry` are always the same one.
export function loadDashboard(
  definitionText: string,
  manifestText: string,
  registry: WidgetRegistry = hostWidgetRegistry(),
): { loaded: Loaded } | { error: LoadError } {
  // Bound the paste on the main thread (parse is synchronous) — matches the
  // server's definition cap; a giant paste would only freeze this tab.
  //
  // The cap is in BYTES, as the server's is. `String.length` counts UTF-16 units, which
  // undercounts any non-ASCII text (a euro sign is 1 unit and 3 bytes), so a document the
  // server would refuse passed this check.
  if (new TextEncoder().encode(definitionText).length > MAX_PASTE_BYTES) {
    return { error: { code: 'definitionTooLarge' } };
  }

  // The definition (required).
  let definition: DashboardDefinition;
  try {
    definition = migrateToSlots(parseDashboardDefinition(JSON.parse(definitionText), { catalog: registry.catalog }));
  } catch (err) {
    if ((err as DashboardDefinitionError | null)?.code === 'schemaTooNew') return { error: { code: 'definitionTooNew' } };
    return { error: { code: 'definitionInvalid', detail: errorDetail(err) } };
  }

  // The manifest (optional — empty → no overrides).
  if (manifestText.trim() === '') return { loaded: { definition, registry, manifest: {} } };

  let rawManifest: unknown;
  try {
    rawManifest = JSON.parse(manifestText);
  } catch (err) {
    return { error: { code: 'manifestInvalid', detail: errorDetail(err) } };
  }
  if (rawManifest === null || typeof rawManifest !== 'object' || Array.isArray(rawManifest)) {
    return { error: { code: 'manifestNotObject' } };
  }

  // Surface dropped entries (a typo'd shape) rather than silently binding the
  // wrong entity — or, for a stripped template, an unexplained blank widget. The
  // parser reports which slots it refused, so this names them.
  const { bindings: manifest, dropped } = parseBindingManifest(rawManifest);
  if (dropped.length > 0) {
    return { error: { code: 'manifestDropped', slots: dropped } };
  }

  return { loaded: { definition, registry, manifest } };
}

/**
 * Load the PUBLISHED snapshot of a dashboard by its token, then run it through exactly
 * the path a pasted definition takes (loadDashboard), so the two doors cannot disagree
 * about how a document is parsed, migrated or bound.
 *
 * Only the published snapshot is ever requested. The draft is author-only on the
 * server, so a viewer asking for it would be refused; and a board nobody has published
 * is reported as such rather than rendered blank.
 *
 * Every failure is a returned code, never a throw -- see the header.
 */
export async function loadPublishedDashboard(
  token: string,
  manifestText: string,
  registry: WidgetRegistry = hostWidgetRegistry(),
): Promise<{ loaded: Loaded } | { error: LoadError }> {
  let definition: string;
  try {
    const data = await gql('dashboard-management', PUBLISHED_DASHBOARD, { token: token.trim() });
    if (!data.publishedDashboard) return { error: { code: 'dashboardNotFound' } };
    definition = data.publishedDashboard.definition;
  } catch (err) {
    return { error: fetchError(err) };
  }
  const result = loadDashboard(definition, manifestText, registry);
  return withWidgetCode('loaded' in result ? { loaded: { ...result.loaded, token: token.trim() } } : result);
}

// withWidgetCode waits for the code of a loaded board's lazily loaded widgets, so the board's
// first frame is the whole board rather than empty boxes still filling in. BOTH doors go through
// it -- the published snapshot above and the paste in App -- so neither can show the other's
// half-drawn frame. Never rejects: a chunk that fails still fails in its widget, where the
// widget's error boundary shows it.
export async function withWidgetCode<R extends { loaded: Loaded } | { error: LoadError }>(result: R): Promise<R> {
  if ('loaded' in result) {
    await preloadWidgets(result.loaded.registry, result.loaded.definition.widgets.map((w) => w.type));
  }
  return result;
}

// Classify a failed fetch by the server's machine-readable code where there is one, and
// by the HTTP-level shape otherwise -- never by the wording of its message.
function fetchError(err: unknown): LoadError {
  if (err instanceof GraphQLRequestError) {
    const codes = (err.errors ?? []).map((e) => e.extensions?.code);
    if (codes.includes('NOT_PUBLISHED')) return { code: 'dashboardNotPublished' };
  }
  // The server's authorization refusal is a plain error over HTTP 200 with no code, so it
  // is recognised by the SDK's own classifier rather than by a code of ours.
  if (isForbiddenError(err)) return { code: 'dashboardForbidden' };
  return { code: 'dashboardFetchFailed', detail: errorDetail(err) };
}

// The most dashboards the list offers. Past it the list says how many more there are, and
// the token field below still opens any of them.
export const DASHBOARD_LIST_LIMIT = 200;

/**
 * The published dashboards this viewer may open, by name, and whether the tenant holds
 * more than one page of dashboards (so the list may be missing some). A refusal or an
 * outage is answered as an error rather than as an empty list, so "nothing is shared with
 * you" is never shown for "the request failed".
 */
export async function listOpenableDashboards(): Promise<
  { dashboards: DashboardListItem[]; more: boolean } | { error: LoadError }
> {
  try {
    const data = await gql('dashboard-management', DASHBOARDS, {
      criteria: { pageNumber: 1, pageSize: DASHBOARD_LIST_LIMIT },
    });
    const published = data.dashboards.results
      .filter((d) => d.publishedVersion != null)
      .sort((a, b) => (a.name || a.token).localeCompare(b.name || b.token));
    const total = data.dashboards.pagination.totalRecords ?? data.dashboards.results.length;
    return { dashboards: published, more: total > data.dashboards.results.length };
  } catch (err) {
    return { error: fetchError(err) };
  }
}
