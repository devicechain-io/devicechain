// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A lab-only widget that reports what the host handed it through the SDK's ambient contexts. It
// exists to make a split SDK visible: a widget whose SDK is a second copy reads the DEFAULT of
// every context (no theme root) because the host's provider wrote to a different one.
import { WidgetFrame, defineWidget, useWidgetThemeRoot } from '@devicechain/widget-sdk';

export const PROBE_ID = 'lab/context-probe';

export const contextProbeWidget = defineWidget({
  descriptor: {
    id: PROBE_ID,
    version: '1.0.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Context probe', category: 'Lab', description: 'Reports the SDK context the host provided.' },
    channel: 'none',
    datasource: { mode: 'none' },
    binding: {},
    options: {},
    defaults: {},
    interactions: {},
    layout: { defaultSpan: { cols: 4, rows: 2 }, minSpan: { cols: 2, rows: 1 }, maxSpan: { cols: 8, rows: 4 } },
  },
  implementation: {
    kind: 'trusted-react',
    component: () => {
      const root = useWidgetThemeRoot();
      return (
        <WidgetFrame title="Context probe">
          <span data-testid="probe-root">{root ? (root.getAttribute('data-lab-theme') ?? 'unnamed root') : 'no theme root'}</span>
        </WidgetFrame>
      );
    },
  },
});
