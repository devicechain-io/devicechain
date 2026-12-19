// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The custom @xyflow/react node for the automation canvas (ADR-053 slice 9b). A single node
// component renders every catalog type: a titled card with typed connection handles (one per
// declared port), a one-line config summary, and a compile-diagnostic state. The typed handles
// are what the editor's isValidConnection reads to forbid a cross-typed wire before the server
// re-checks it.

import { TextTooltip } from '@/components/ui/tooltip';
import { memo } from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { Handle, Position, type NodeProps } from '@xyflow/react';
import {
  NODE_CATALOG,
  OP_SYMBOL,
  type CompareOp,
  type NodeType,
  type PortType,
} from './model';
import '@/i18n/lazy/deviceProfiles';

// The data an editor node carries: its canvas type, opaque config, the latest compile diagnostic (an
// error message from compileCanvas, anchored to this node), and — while a firing is selected in the
// preview panel — that firing's trace disposition for this node (slice 9e overlay).
export interface CanvasNodeData {
  nodeType: NodeType;
  config: Record<string, unknown>;
  diagnostic?: string;
  // An advisory (amber) finding on this node: the graph compiled, but the author should read it.
  warning?: string;
  traceDisposition?: string;
  traceDetail?: string;
  [key: string]: unknown;
}

// TRACE_STYLE maps a node's per-firing disposition (slice 9e) to its overlay badge labelKey +
// colors. The palette reads at a glance: green = the signal flowed (passed/raised/sent/cleared/
// delivered), muted = it stopped or was inert (blocked/skipped/inert), and a distinct emerald for
// a resolve. labelKey is resolved via t() at render (this is a plain module-level table, not a
// component), mirroring NODE_CATALOG's labelKey design in model.ts.
const TRACE_STYLE: Record<string, { labelKey: string; badge: string; border: string }> = {
  delivered: { labelKey: 'nodeTraceDelivered', badge: 'bg-blue-500/15 text-blue-700 dark:text-blue-400', border: 'border-blue-500' },
  raised: { labelKey: 'nodeTraceRaised', badge: 'bg-destructive/15 text-destructive', border: 'border-destructive' },
  resolved: { labelKey: 'nodeTraceResolved', badge: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-400', border: 'border-emerald-500' },
  passed: { labelKey: 'nodeTracePassed', badge: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-400', border: 'border-emerald-500' },
  blocked: { labelKey: 'nodeTraceBlocked', badge: 'bg-amber-500/15 text-amber-700 dark:text-amber-400', border: 'border-amber-500' },
  skipped: { labelKey: 'nodeTraceSkipped', badge: 'bg-muted text-muted-foreground', border: 'border-muted-foreground/40' },
  sent: { labelKey: 'nodeTraceSent', badge: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-400', border: 'border-emerald-500' },
  cleared: { labelKey: 'nodeTraceCleared', badge: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-400', border: 'border-emerald-500' },
  inert: { labelKey: 'nodeTraceInert', badge: 'bg-muted text-muted-foreground', border: 'border-muted-foreground/40' },
};

const PORT_COLOR: Record<PortType, string> = {
  stream: '#3b82f6', // blue — the event stream (DETECT)
  signal: '#f59e0b', // amber — a detection signal (DETECT→REACT)
  value: '#10b981', // green — a computed value (compute node → condition/branch value input)
};

const str = (v: unknown): string => (typeof v === 'string' ? v : '');
const num = (v: unknown): string => (typeof v === 'number' ? String(v) : '');

// boundSummary renders a leaf's right-hand side (literal value or device attribute).
function boundSummary(threshold: unknown): string {
  if (threshold && typeof threshold === 'object') {
    const b = threshold as { kind?: string; value?: number; attribute?: string };
    if (b.kind === 'literal') return String(b.value ?? '');
    if (b.kind === 'attribute') return `@${b.attribute ?? ''}`;
  }
  return '';
}

// leafSummary renders a when-leaf: structured `metric op bound`, raw CEL, or empty. `t` is the
// deviceProfiles-scoped translate function, threaded down from CanvasNodeView (this is a plain
// function, not a component, so it cannot call the hook itself).
function leafSummary(t: TFunction, when: unknown): string {
  if (!when || typeof when !== 'object') return t('nodeEveryEvent');
  const w = when as { metric?: string; op?: string; threshold?: unknown; cel?: string };
  if (w.cel) return t('nodeCelPrefix', { cel: w.cel });
  if (!w.metric) return t('nodeEveryEvent');
  const op = OP_SYMBOL[(w.op as CompareOp) ?? 'gt'] ?? w.op ?? '';
  return `${w.metric} ${op} ${boundSummary(w.threshold)}`.trim();
}

const ms = (v: unknown): string => {
  const n = typeof v === 'number' ? v : 0;
  if (n === 0) return '0';
  if (n % 3_600_000 === 0) return `${n / 3_600_000}h`;
  if (n % 60_000 === 0) return `${n / 60_000}m`;
  if (n % 1000 === 0) return `${n / 1000}s`;
  return `${n}ms`;
};

// summarize is the one-line description shown on a node card — a fast read of what it detects.
// `t` is the deviceProfiles-scoped translate function; summarize is a plain function (not a
// component), so it cannot call useTranslation itself — CanvasNodeView threads its own `t` in.
// Note: agg/windowMode/op-symbol/unit fragments (avg, tumbling, Δ, /s, …) are the rules-native
// vocabulary shown verbatim to the author (same discipline as OP_SYMBOL and the inspector's
// Select options for these enums) — intentionally not localized.
export function summarize(t: TFunction, type: NodeType, config: Record<string, unknown>): string {
  const c = config;
  switch (type) {
    case 'source': {
      const scope = c.scope as { profileToken?: string } | undefined;
      return scope?.profileToken ? t('nodeScopeProfile', { token: scope.profileToken }) : t('nodeNoScope');
    }
    case 'threshold':
      return leafSummary(t, c.when);
    case 'duration':
      return t('nodeDurationSummary', { leaf: leafSummary(t, c.when), duration: ms(c.holdMs) });
    case 'absence':
      return t('nodeSilentFor', { duration: ms(c.timeoutMs) });
    case 'connectivity':
      return t('nodeConnectivitySummary');
    case 'aggregate': {
      const metric = c.agg === 'count' ? '' : `(${str(c.metric)})`;
      const win = c.windowMode === 'session' ? t('nodeAggregateGap', { duration: ms(c.gapMs) }) : c.windowMode === 'count' ? t('nodeAggregateEventCount', { count: num(c.count) }) : ms(c.windowMs);
      return `${str(c.agg)}${metric} ${OP_SYMBOL[(c.op as CompareOp) ?? 'gt'] ?? ''} ${num(c.threshold)} · ${str(c.windowMode)} ${win}`;
    }
    case 'deltaRate':
      return `Δ${str(c.metric)}${c.rate ? '/s' : ''} ${OP_SYMBOL[(c.op as CompareOp) ?? 'gt'] ?? ''} ${num(c.threshold)}`;
    case 'repeating':
      return t('nodeRepeatingSummary', { count: num(c.count), leaf: leafSummary(t, c.when), duration: ms(c.windowMs) });
    case 'correlation':
      return t('nodeCorrelationSummary', { count: num(c.count), anchor: str(c.anchorType), duration: ms(c.windowMs) });
    case 'branch':
      return str(c.when) ? t('nodeBranchIf', { when: str(c.when) }) : t('nodeBranchIfEmpty');
    case 'action':
      return c.action === 'sendCommand' ? t('nodeActionSend', { command: str(c.command) || '…' }) : t('nodeActionRaiseAlarm', { key: str(c.alarmKey) || str(c.alarmKeyTemplate) }).trim();
    case 'compute':
      return str(c.name) ? t('nodeComputeSummary', { name: str(c.name), expr: str(c.expr) || '…' }) : t('nodeComputeEmpty');
  }
}

// CanvasNodeView renders one node with its typed handles and diagnostic state.
export const CanvasNodeView = memo(function CanvasNodeView({ data, selected }: NodeProps) {
  const { t } = useTranslation('deviceProfiles');
  const d = data as CanvasNodeData;
  const spec = NODE_CATALOG[d.nodeType];
  const name = str(d.config.name);
  const hasError = !!d.diagnostic;
  const hasWarning = !hasError && !!d.warning;
  // The slice-9e trace overlay: when a firing is selected in the preview panel, this node carries its
  // disposition for that firing. An error border still wins (a broken node is more urgent than a
  // trace), but the trace border otherwise takes precedence over plain selection.
  const traceStyle = d.traceDisposition ? TRACE_STYLE[d.traceDisposition] : undefined;

  const detail = d.traceDetail ?? d.diagnostic ?? d.warning;
  return (
    <TextTooltip text={detail}>
      <div
        className={[
          'min-w-44 max-w-64 rounded-md border bg-card px-3 py-2 text-card-foreground shadow-sm transition-colors',
          hasError ? 'border-destructive' : hasWarning ? 'border-amber-500' : traceStyle ? traceStyle.border : selected ? 'border-primary' : 'border-border',
        ].join(' ')}
        tabIndex={detail ? 0 : undefined}
      >
        {/* Target (input) handles on the left. */}
        {Object.entries(spec.in).map(([port, ptype], i) => (
          <Handle
            key={`in-${port}`}
            type="target"
            position={Position.Left}
            id={port}
            style={{ top: 24 + i * 16, width: 10, height: 10, background: PORT_COLOR[ptype], border: '1px solid var(--background)' }}
          />
        ))}
        {/* Source (output) handles on the right. */}
        {Object.entries(spec.out).map(([port, ptype], i) => (
          <Handle
            key={`out-${port}`}
            type="source"
            position={Position.Right}
            id={port}
            style={{ top: 24 + i * 16, width: 10, height: 10, background: PORT_COLOR[ptype], border: '1px solid var(--background)' }}
          />
        ))}

        <div className="flex items-center justify-between gap-2">
          <span className="text-[10px] font-medium uppercase tracking-wide text-muted-foreground">{t(spec.labelKey)}</span>
          {traceStyle ? (
            <span className={['rounded px-1 py-0.5 text-[9px] font-semibold uppercase tracking-wide', traceStyle.badge].join(' ')}>{t(traceStyle.labelKey)}</span>
          ) : (
            hasError ? <span className="h-1.5 w-1.5 rounded-full bg-destructive" /> : hasWarning && <span className="h-1.5 w-1.5 rounded-full bg-amber-500" />
          )}
        </div>
        {name && <div className="truncate text-sm font-medium">{name}</div>}
        <div className="mt-0.5 truncate text-xs text-muted-foreground">{summarize(t, d.nodeType, d.config)}</div>
        {detail && <p className="hidden text-xs wrap-anywhere text-muted-foreground [@media(hover:none)]:block">{detail}</p>}
      </div>
    </TextTooltip>
  );
});
