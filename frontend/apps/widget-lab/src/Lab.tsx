// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { DEFAULT_GRID } from '@devicechain/dashboards';
import type { WidgetRegistry } from '@devicechain/host-widgets';
import type { ErasedWidgetDefinition } from '@devicechain/widget-sdk';
import { useMemo, useState } from 'react';

import { buildLabDefinition, limitsOf, resolveSpan, type SpanChoice } from './lab-board';
import { LAB_FAULT_MESSAGE, buildLabRegistry, createFaultSwitch, withFault, type FaultSwitch } from './lab-registry';
import { LAB_STATES, type LabState } from './lab-sources';
import { LAB_THEMES, LabPane } from './LabPane';

import './lab.css';

const SPAN_CHOICES: readonly SpanChoice[] = ['min', 'default', 'max', 'custom'];

function describeLimits(limits: ReturnType<typeof limitsOf>): string {
  const axis = (v: { cols?: number; rows?: number } | undefined) => (v ? `${v.cols ?? '-'} x ${v.rows ?? '-'}` : 'none');
  return `min ${axis(limits?.minSpan)}, max ${axis(limits?.maxSpan)} (cells)`;
}

export function Lab({ widgets }: { widgets: readonly ErasedWidgetDefinition[] }) {
  // The widgets under test are the entry's, in order; the first is selected.
  const [selected, setSelected] = useState<string>(widgets[0]?.descriptor.id ?? '');
  const [state, setState] = useState<LabState>('sample');
  const [choice, setChoice] = useState<SpanChoice>('default');
  const [custom, setCustom] = useState({ cols: 6, rows: 3 });
  const fault = useMemo<FaultSwitch>(() => createFaultSwitch(false), []);
  fault.throwing = state === 'error';

  const built = useMemo(
    () => buildLabRegistry(widgets.map((w) => (w.descriptor.id === selected ? withFault(w, fault) : w))),
    [widgets, selected, fault],
  );

  if (!built.ok) {
    return (
      <div className="lab-shell">
        <h1>Widget lab</h1>
        <div className="lab-issues" role="alert">
          <p>The registry refused these widgets, so nothing is rendered:</p>
          <ul>
            {built.issues.map((issue, i) => (
              <li key={i}>
                {issue.id} {issue.path}: {issue.message}
              </li>
            ))}
          </ul>
        </div>
      </div>
    );
  }

  const registry: WidgetRegistry = built.registry;
  const descriptor = registry.descriptor(selected);
  if (!descriptor) {
    return (
      <div className="lab-shell">
        <h1>Widget lab</h1>
        <p>No widget loaded. Export `widgets` from the entry module (see src/default-entry.ts).</p>
      </div>
    );
  }
  const resolved = resolveSpan(descriptor, choice, custom, DEFAULT_GRID.columns);
  const definition = buildLabDefinition(registry, selected, resolved.span);

  return (
    <div className="lab-shell">
      <h1>Widget lab</h1>
      <div className="lab-controls">
        <label>
          Widget
          <select value={selected} onChange={(e) => setSelected(e.target.value)}>
            {widgets.map((w) => (
              <option key={w.descriptor.id} value={w.descriptor.id}>
                {w.descriptor.display.title} ({w.descriptor.id})
              </option>
            ))}
          </select>
        </label>
        <label>
          State
          <select value={state} onChange={(e) => setState(e.target.value as LabState)}>
            {LAB_STATES.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
        </label>
        <label>
          Size
          <select value={choice} onChange={(e) => setChoice(e.target.value as SpanChoice)}>
            {SPAN_CHOICES.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
        </label>
        {choice === 'custom' && (
          <>
            <label>
              Columns
              <input type="number" value={custom.cols} onChange={(e) => setCustom({ ...custom, cols: Number(e.target.value) })} />
            </label>
            <label>
              Rows
              <input type="number" value={custom.rows} onChange={(e) => setCustom({ ...custom, rows: Number(e.target.value) })} />
            </label>
          </>
        )}
        <span data-testid="span-readout">
          {resolved.span.cols} x {resolved.span.rows} cells{resolved.clamped ? ' (held to the widget limits)' : ''}; {describeLimits(limitsOf(descriptor))}
        </span>
      </div>
      {state === 'error' && <p>The widget is made to throw ({LAB_FAULT_MESSAGE}). Switch the state back, then use the widget&apos;s Reset control.</p>}
      <div className="lab-panes">
        {LAB_THEMES.map((theme) => (
          <LabPane key={`${theme}-${state}`} theme={theme} definition={definition} registry={registry} state={state} />
        ))}
      </div>
    </div>
  );
}
