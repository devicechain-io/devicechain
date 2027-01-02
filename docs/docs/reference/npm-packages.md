---
sidebar_position: 3
title: npm Packages
---

# npm Packages

The dashboard runtime is published to npm. A React application outside this repository can install
it and render live DeviceChain dashboards.

:::note Status
From v1.0.0 these packages follow the [versioning policy](../deployment/versioning-policy.md): public
exports change incompatibly only in a major release, and a deprecation is announced in the release notes
first. Read the release notes before upgrading. They are ESM-only and built for a bundler — see
[What these packages assume](#what-these-packages-assume).
:::

## What is published

| Package | What it is |
|---|---|
| [`@devicechain/client`](https://www.npmjs.com/package/@devicechain/client) | The TypeScript SDK: auth token handling, GraphQL over fetch, JWT decode, and live subscriptions. Framework-agnostic; no React. |
| [`@devicechain/dashboards`](https://www.npmjs.com/package/@devicechain/dashboards) | The `DashboardHub`, which owns the connection, resolves selectors and multiplexes telemetry subscriptions. Also the definition, selector, slot and binding-manifest types. |
| [`@devicechain/widgets`](https://www.npmjs.com/package/@devicechain/widgets) | The React widgets and the renderer that lays a board out. |
| [`@devicechain/widget-sdk`](https://www.npmjs.com/package/@devicechain/widget-sdk) | The contract for writing a dashboard widget as a React component: `defineWidget`, `createWidgetRegistry` (the sealed registry a host builds from the built-ins and its own widget packages) and the option helpers. Its peers are `@devicechain/dashboards`, `echarts` and `react`. See [Writing a custom widget](../guides/writing-a-custom-widget.md). |
| [`@devicechain/brand`](https://www.npmjs.com/package/@devicechain/brand) | The brand tokens and the generated stylesheets. Optional: the widgets are themed entirely with CSS custom properties and require none of it. |

```bash
npm install @devicechain/widgets @devicechain/dashboards @devicechain/client \
            graphql react react-dom
```

`@devicechain/dashboards`, `@devicechain/client` and `@devicechain/widget-sdk` are **peer dependencies** of the widgets, pinned
to the exact same version. npm 7 and later install peers for you, so that install line is all you
need.

The pin is deliberate: it stops npm from quietly nesting a second copy of the SDK under the widgets.
Two copies would be worse than an error. The runtime tells "you are not allowed to see this" apart
from "the connection dropped" by the identity of the error class it catches, and an error thrown by
one copy is not an instance of the other copy's class. A permission refusal would then read as an
outage.

## Public entry points

Import only the paths exposed in each package's `exports` map:

| Package | Entry points |
| --- | --- |
| `@devicechain/client`, `@devicechain/dashboards` | Root API and `/package.json` |
| `@devicechain/widget-sdk` | Root API, `/echarts`, `/empty-state`, `/strict-csp`, `/thresholds` (Preview), `/package.json` |
| `@devicechain/widgets` | Root API, `/host-context`, `/distribution`, `/vite`, `/scada` (Preview), `/package.json` |
| `@devicechain/brand` | `/tokens.json`, `/tokens`, `/css/brand.css`, `/css/shadcn.css`, `/css/infima.css`; no root API |

The widget SDK's root is chart-free. Its `/echarts` entry exports `EChart`,
`loadChartEngine`, option builders and chart themes. `/empty-state` exports
`WidgetEmptyState` for explained empty results. `/strict-csp` exports
`configureStrictCsp`, `strictCspEnabled` and `plainTooltipText` (also root exports).
Use `@devicechain/widgets/host-context` for map providers above lazy dashboard
routes, and `/vite` for the Vite-specific `viteMapRuntime`.

For browser authentication and typed string documents, see the
[client README](https://github.com/devicechain-io/devicechain/tree/main/frontend/packages/client).
For live hub channels, recorded playback, history and editor helpers, see the
[dashboards README](https://github.com/devicechain-io/devicechain/tree/main/frontend/packages/dashboards).
The [.NET and Unity API guide](./csharp-sdk.md) covers those platforms separately.

`isStaleWrite(err)` from `@devicechain/client` recognizes an optimistic-concurrency
refusal by `extensions.code: STALE_WRITE`, falling back to the phrase
`modified by another writer` for older servers. Keep the unsaved draft and ask the
user to reload before retrying. A stale write is distinct from a uniqueness `CONFLICT`.

## Versions and dist-tags

All five packages are published together, at one version, from the release that cuts the platform
itself. Version `0.14.0` of the widgets goes with version `0.14.0` of the SDK; there is no
independent package versioning to reason about.

| Tag | Points at |
|---|---|
| `latest` | The most recent **stable** release. This is what a bare `npm install` resolves. |
| `next` | The most recent **prerelease** (`-rc.1` and friends). Opt in with `npm install @devicechain/widgets@next`. |

Every version published by the release workflow carries
[npm provenance](https://docs.npmjs.com/generating-provenance-statements): a signed, publicly
verifiable statement of which repository, workflow and commit built it. npmjs.com shows it on the
package page. Every version from `0.14.0` onward carries it.

The exception is the `0.14.0-0` bootstrap versions. They were published by hand to create the
packages in the first place, and predate the workflow that signs them.

## Render a board

```tsx
import { DashboardRenderer } from '@devicechain/widgets';
import { DashboardHub, parseDashboardDefinition } from '@devicechain/dashboards';

const hub = new DashboardHub({ resolver, authorities: user.authorities });
const definition = parseDashboardDefinition(json);

<DashboardRenderer definition={definition} hub={hub} actions={hub} />;
```

The renderer draws the board over its own default time range, live, with no control. To give
viewers the time-range picker and pause, hold the range with `useBoardTimeRange` and pass it as
`timeRange`, and put `TimeRangeBar` wherever your header is. To show whether live data is arriving,
render `HubConnectionBadge` with the state from `useHubConnectionState(hub)`. Both come from
`@devicechain/widget-sdk`. The badge takes its words from you, as `labels`, and so does the bar (it
falls back to English), so both can follow your application's language. `density` overrides the density the board was authored with, and `palette` the palette (`operator` draws the board in the
operator palette, scoped to the board's own element; `@devicechain/widget-sdk` exports its tokens as
`OPERATOR_THEME_TOKENS` and its class as `OPERATOR_THEME_CLASS` for a host that styles its own chrome to match).

```tsx
import { HubConnectionBadge, useHubConnectionState } from '@devicechain/widget-sdk';
import { DashboardRenderer, TimeRangeBar, useBoardTimeRange } from '@devicechain/widgets';

function BoardWithControls() {
  const [range, controls] = useBoardTimeRange(definition.timeRange?.defaultSeconds);
  const connection = useHubConnectionState(hub);

  return (<>
<TimeRangeBar state={range} controls={controls} />
<HubConnectionBadge state={connection} labels={{ live: 'Live', reconnecting: 'Reconnecting', offline: 'Offline' }} />
<DashboardRenderer definition={definition} hub={hub} actions={hub} timeRange={range} />
  </>);
}
```

Omit `actions` for a strictly read-only mount, and the acting widgets render inert:

- The alarm table omits its acknowledge and clear controls altogether.
- The command widget keeps its parameter form and Send button on screen, but disabled, with a
  notice that the viewer has no permission to issue commands.

That is the whole opt-in, and it is a second layer on top of the server's checks. A viewer who never
receives `actions` cannot write from the board no matter what it contains, and the server enforces
`alarm:write` and `command:write` regardless.

See [Dashboards](../concepts/dashboards.md) for what a definition is, how slots and binding
manifests let one definition serve many devices, and how the standalone `/dash` viewer uses them.

## Widget imports in v2.0 {#widget-imports-v20}

Import widget authoring helpers, hooks, providers, styles and types from `@devicechain/widget-sdk`. Import ECharts components, option builders and chart theme helpers from `@devicechain/widget-sdk/echarts`. The legacy re-exports from `@devicechain/widgets` have been removed.

- Import `BuiltinOptionIssue` from `@devicechain/widgets` in place of `OptionIssue`.
- Read `builtinWidgetDescriptors[id].channel` and `builtinWidgetDescriptors[id].datasource.mode !== 'none'` in place of `WIDGET_CHANNEL[id]` and `WIDGET_BINDS_DATASOURCE[id]`.
- Import `isTerminalCommandStatus` from `@devicechain/dashboards` in place of `isTerminalStatus`.
- Handle `fleet` in exhaustive switches on `DatasourceSelector['kind']` or `DatasourceSelectorKind`, and `fleet-total` in switches on `WidgetType`.

## Render a map {#map-host-wiring}

The map widget needs one thing from you, and if you skip it the map fails quietly.

MapLibre parses vector tiles in a web worker, and it derives that worker's URL at runtime from its
own module URL. That is a computed string no bundler can trace, so:

1. No bundler emits the worker file.
2. The browser 404s it.
3. `new Worker()` does not throw.
4. The map renders as an empty box with nothing in the console.

Only your bundler can emit that file, which is why the URL has to come from you.

### Vite {#vite}

On Vite it is one import:

```tsx
import { MapRuntimeProvider } from '@devicechain/widgets';
import { viteMapRuntime } from '@devicechain/widgets/vite';

<MapRuntimeProvider runtime={viteMapRuntime}>
  <DashboardRenderer definition={definition} hub={hub} />
</MapRuntimeProvider>;
```

### Other bundlers {#other-bundlers}

On any other bundler you supply the URL yourself. There is one requirement, and it is the whole of
the difficulty: MapLibre loads that URL as a **module worker**, so whatever you serve there must be a
module with no unresolved imports left in it. `maplibre-gl/dist/maplibre-gl-worker.mjs` is not one
on its own — its first line imports a sibling, `maplibre-gl-shared.mjs`.

:::danger Do not point at a lone copy of the worker file
In particular, do not use `new URL('maplibre-gl/dist/maplibre-gl-worker.mjs', import.meta.url)`.
Webpack copies that one file as an asset and never emits the sibling, so the worker dies on its own
first line. You get a 200 on the worker URL, a canvas on screen, markers placed, a build that exited
0, and nothing in the console — and no map in the map.
:::

Two recipes work. On **webpack**, give the worker its own entry, so webpack bundles its imports into
it:

```js
entry: {
  main: './src/index.tsx',
  'maplibre-worker': 'maplibre-gl/dist/maplibre-gl-worker.mjs',
},
output: {
  filename: (data) =>
    data.chunk.name === 'maplibre-worker' ? 'maplibre-worker.js' : '[name].[contenthash].js',
},
```

Then point at the filename you chose:

```tsx
const runtime = { workerUrl: '/maplibre-worker.js' };
```

Or, on **any bundler at all**, copy the two files yourself into one served directory:

```tsx
//   maplibre-gl/dist/maplibre-gl-worker.mjs  ->  public/vendor/
//   maplibre-gl/dist/maplibre-gl-shared.mjs  ->  public/vendor/
const runtime = {
  workerUrl: '/vendor/maplibre-gl-worker.mjs',
  loadStyles: () => import('maplibre-gl/dist/maplibre-gl.css'),
};
```

`loadStyles` is optional; you can import MapLibre's stylesheet eagerly yourself instead. Supplying
it here keeps the 83 KB (10.7 KB gzipped) on the map's lazy chunk, so a viewer who never opens a map
downloads none of it.

A map widget with no provider above it renders a visible notice, not a blank canvas. That is
deliberate, so an unwired host can see what is missing rather than having to guess.

### `maplibre-gl` is a peer dependency

Declare it in your own application, alongside the widgets:

```bash
npm install maplibre-gl
```

There are two reasons:

- **Ownership.** The worker URL is yours to emit, so the library has to be yours to own.
- **Version skew.** If your app supplied the worker while the widgets resolved MapLibre from a copy
  of their own, a worker built from one version would drive a main thread on another. The result is
  the same blank map, by a different route. A peer dependency guarantees one shared copy.

If your application does not declare it, npm's hoisting still lets the import resolve. It keeps
working until someone installs with pnpm's strict mode or a similar isolated layout, where a
dependency nobody declared is a dependency nobody gets.

## Basemap tiles

`TenantBasemapProvider` supplies the tile source, and it is optional: with no provider, the map
draws a bundled world basemap of continents and borders. The resolution cascade lives in `@devicechain/client`, so every
DeviceChain surface resolves a per-user override over the tenant default in the same way. See
[Basemaps](../concepts/basemaps.md).

## Theming

Every color, radius and font the widgets use comes from a CSS custom property, so you restyle them
by setting variables on any ancestor element. There is no Tailwind, no global stylesheet and no
opinion about your application's shell. The DeviceChain values ship as `@devicechain/brand`; nothing
requires them.

## What these packages assume

| | |
|---|---|
| **Module format** | ESM only. There is no CommonJS build. |
| **React** | 19. |
| **Bundler** | Vite or webpack. |
| **TypeScript resolution** | The emitted declarations use extensionless specifiers, which resolve under `moduleResolution: "bundler"` and not under `node16`/`nodenext`. |

Those are the supported combinations, and the line between "supported" and "probably fine" is drawn
on purpose. They are tested in a real browser against three applications built outside this
repository from the packed tarballs:

- one on Vite,
- one on webpack,
- one on the copy-the-worker recipe above, also built with webpack.

Each one renders the map and is checked on the tiles it actually fetched and the markers it actually
placed. "It rendered" is not enough, because that is exactly the assertion the map widget's failure
mode passes.

Nothing there exercises Rollup or esbuild consumers, Next.js or React Server Components, CommonJS
consumers, or `node16`/`nodenext` resolution. Rollup and esbuild consume the same plain ESM and are
expected to work, but they sit on the "probably fine" side of the line. The rest are untested rather
than known-broken. This page will say so when that changes.

## Build against the workspace {#building-against-the-workspace-instead}

Everything above describes installing from the registry. Inside this repository the packages are
also the source of truth: the console and the `/dash` viewer both build against the same `dist` a
consumer downloads, not against the TypeScript sources, so a break in the published artifact breaks
those applications too. If you are working on DeviceChain itself, see the
[local development guide](../guides/local-development.md).
