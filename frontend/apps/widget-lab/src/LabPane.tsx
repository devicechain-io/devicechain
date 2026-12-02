// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { DashboardDefinition } from '@devicechain/dashboards';
import type { WidgetRegistry } from '@devicechain/host-widgets';
import { DashboardRenderer } from '@devicechain/widgets';
import { useEffect, useMemo, useState } from 'react';

import { labSource, type LabState } from './lab-sources';

export const LAB_THEMES = ['dark', 'light'] as const;
export type LabTheme = (typeof LAB_THEMES)[number];

// One preview pane: its OWN theme root element, handed to the real DashboardRenderer as
// `themeRoot`, so a chart in this pane reads its colours here and nowhere else. Two panes on a
// page therefore carry two palettes at once, which a document-level theme cannot show.
export function LabPane({
  theme,
  definition,
  registry,
  state,
}: {
  theme: LabTheme;
  definition: DashboardDefinition;
  registry: WidgetRegistry;
  state: LabState;
}) {
  const [root, setRoot] = useState<HTMLDivElement | null>(null);
  const source = useMemo(() => labSource(state), [state]);
  useEffect(() => () => source.disposeAll(), [source]);
  return (
    <section data-testid={`pane-${theme}`} data-state={state}>
      <div ref={setRoot} className={`lab-theme lab-theme-${theme}`} data-lab-theme={theme}>
        {root && (
          <DashboardRenderer
            definition={definition}
            registry={registry}
            hub={source}
            actions={source}
            seedHistory={false}
            bindings={{}}
            themeRoot={root}
          />
        )}
      </div>
    </section>
  );
}
