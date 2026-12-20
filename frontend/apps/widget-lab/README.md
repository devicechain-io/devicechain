<!--
Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0
-->

# Widget lab

A local bench for a custom widget. It is not shipped and not deployed.

```bash
cd frontend
npm run widget-lab                                    # opens on the bundled example widgets
WIDGET_LAB_ENTRY=path/to/entry.ts npm run widget-lab  # opens on yours
```

An entry module exports `widgets`: the values `defineWidget` returned (see `src/default-entry.ts`).

## 3D prototype

With the lab running, open [the scene bench](http://localhost:5176/scene.html). This separate
entry supplies sample measurements and device alarms to the shared dashboard renderer. The
ordinary lab and deployment registries stay unchanged. In `frontend/apps/widget-lab`, run
`npm run build -- --mode scene3d` to measure its production chunks. To check picking, keyboard
selection, reduced motion and 50 WebGL mounts, run `node scripts/scene-check.mjs` against the
running lab. An optional URL argument selects another server. Set `CHROMIUM_PATH` to use a
local Chromium executable.

The [scene descriptions](../host-widgets/src/scene3d/scenes.json) are trusted build inputs.
Each describes one device slot, a freshness limit in seconds, temperature breaks in °C and
the parts to draw. A part names its shape, position, measurement and effect. The pump expects
rpm, percent, °C and bar. The optional selection target is another device slot.

To keep a stored board portable, save the native table returned by `sceneTable` with its
optional `scene` reference. The [lab entry](src/scene.tsx) shows how to opt in. Compose
`widgets` from `@devicechain/host-widgets/scene3d`, apply `upgradeTable` to the render copy
before parsing it through that registry, and pass the board source through `SceneSource` for
the alarm channel. Persist the original table. Without the opt-in, the same readings still
appear in the normal table.

## What it does

The lab does not draw the widget itself. The widgets are composed with the built-ins by the host's
own factory (`createHostWidgetRegistry`, i.e. the SDK's `createWidgetRegistry`), a one-widget board
is written and parsed with that registry's catalog, and the shared `DashboardRenderer` draws it.

| Preview | How |
| --- | --- |
| Size | `min`, `default`, `max` or a custom span. Every request is held inside the limits the descriptor declares, by the editor's own `clampSpan` over `spanLimitsOfLayout`. |
| Theme | A dark and a light pane side by side. Each pane has its own theme root element, passed to the renderer as `themeRoot`; nothing is set on the document. |
| State | `sample` (generated readings), `empty`, `loading`, `unavailable` (the bound device does not resolve) and `error` (the widget is made to throw; the host's error boundary shows it in the widget's own frame, and its Reset control recovers it). |
| Registration | A descriptor the registry refuses is listed with every problem, and nothing is rendered from it. |

`lab/context-probe` is a lab-only widget that reports the theme root it received from the host. It
makes a split SDK visible: a second copy of `@devicechain/widget-sdk` reads the default of every
context.

## Against the published shape

The lab runs against the workspace packages. To check that a widget package works against what is
published, `hack/widget-package-proof.sh all` builds `examples/widget-tank-level` outside the
repository from packed (`npm pack`) SDK tarballs.

## Tests

```bash
npm test -w @devicechain/widget-lab
```
