// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The flow diagram: where a total went, over the board's time range. Each entry is one device's
// measurement and names the entry it is part of. What the parts leave unexplained is drawn as such.

import {
  css, fontVar, formatDateTime, formatValue, optNumber, optString, spaceVar, useElementSize, useWidgetTimeZone, viewerLocale, WidgetFrame,
  type WidgetProps,
} from '@devicechain/widget-sdk';
import { useContext, useId, useState, type KeyboardEvent, type SyntheticEvent } from 'react';

import { TooltipButton } from '../controls/tooltip';
import { seedWindow } from '../seed-window';
import { WidgetDataSourceContext } from '../widget-data-source';
import { correlationChartStrings } from './correlation-chart-strings';
import { distributionStrings } from './distribution-strings';
import { fleetHeatmapStrings } from './fleet-heatmap-strings';
import {
  flowAmount, flowEntries, flowExcess, flowLayout, flowNodes, isPartial, type FlowAmount, type FlowEntry, type FlowNode,
} from './flow-diagram-model';
import { flowDiagramStrings } from './flow-diagram-strings';
import { useSnapshot, useSnapshotRange, type SnapshotSource } from './snapshot-read';

interface Flow {
  nodes: FlowNode[];
  readAt: number;
}

const NONE: SnapshotSource = {};

export function FlowDiagram({ widget }: WidgetProps) {
  const source: SnapshotSource = useContext(WidgetDataSourceContext) ?? NONE;
  const range = useSnapshotRange();
  const found = flowEntries(widget.options?.['entries']);
  const entries = Array.isArray(found) ? found : [];
  const ready = entries.length > 0 && range.inRange && !!source.bucketMeasurements;
  const read = useSnapshot<Flow>(source, JSON.stringify(entries), ready, range, (at) => readFlow(source, entries, range.span, at));

  const locale = viewerLocale();
  const words = flowDiagramStrings(locale);
  let message: string | undefined;
  if (!Array.isArray(found)) {
    message = found.kind === 'many' ? words.many : found.kind === 'incomplete' ? words.incomplete(String(found.at)) : words[found.kind](found.name);
  }
  else if (found.length === 0) message = words.noEntries;
  else if (!range.inRange) message = distributionStrings(locale).rangeTooLarge;
  else if (!source.bucketMeasurements) message = words.unsupported;
  else if (read.status !== 'ready') message = distributionStrings(locale)[read.status];
  return (
    <WidgetFrame title={optString(widget.options, 'title')}>
      {message === undefined && read.status === 'ready'
        ? <FlowView widget={widget} flow={read.value} stale={read.stale} />
        : <p role="status" aria-busy={read.status === 'loading' && ready} style={{ fontSize: fontVar('sm') }}>{message}</p>}
    </WidgetFrame>
  );
}

async function readFlow(source: SnapshotSource, entries: readonly FlowEntry[], span: number, at: number): Promise<Flow> {
  const window = seedWindow(span, at);
  const from = Date.parse(window.startTime);
  const to = Date.parse(window.endTime) + 1;
  const amounts = new Map<string, FlowAmount>();
  let failure: unknown;
  await Promise.all(entries.map(async (entry) => {
    try {
      const buckets = await source.bucketMeasurements!({ kind: 'device', deviceToken: entry.deviceToken, measurements: [entry.measurement] }, window);
      amounts.set(entry.name, flowAmount(buckets, entry, from, to, window.intervalSeconds));
    } catch (error) {
      failure = error;
      amounts.set(entry.name, { why: 'failed', covered: 0 });
    }
  }));
  if ([...amounts.values()].every(({ why }) => why === 'failed')) throw failure;
  return { nodes: flowNodes(entries, amounts), readAt: source.now?.() ?? Date.now() };
}

const note = { flexShrink: 0, color: css('muted-foreground'), fontSize: fontVar('xs'), overflowWrap: 'anywhere' } as const;
const cell = { textAlign: 'end', fontVariantNumeric: 'tabular-nums', padding: `2px ${spaceVar(1)}` } as const;
const idOf = ({ name, rest }: FlowNode) => JSON.stringify([name, rest === true]);

function FlowView({ widget, flow: { nodes, readAt }, stale }: { widget: WidgetProps['widget']; flow: Flow; stale: boolean }) {
  const zone = useWidgetTimeZone();
  const locale = viewerLocale();
  const words = flowDiagramStrings(locale);
  const chart = correlationChartStrings(locale);
  const [asTable, setAsTable] = useState(false);
  const [chosen, setChosen] = useState<string>();
  const detailId = useId();
  const precision = optNumber(widget.options, 'precision');
  const unit = optString(widget.options, 'unit');
  const amount = (n: number) => `${formatValue(n, precision)}${unit ? ` ${unit}` : ''}`;
  const percent = (n: number) => new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: n < 0.1 ? 1 : 0 }).format(n);
  const label = (node: FlowNode) => (node.rest ? (node.incomplete ? words.restUnsure : words.rest) : node.name);
  const measured = new Map(nodes.filter(({ rest }) => !rest).map((node) => [node.name, node.amount]));
  const share = (node: FlowNode) => {
    const whole = node.parent === undefined ? undefined : measured.get(node.parent);
    return node.amount === undefined || !whole ? undefined : percent(node.amount / whole);
  };
  const state = (node: FlowNode) => (node.why === 'failed' ? words.failedEntry : node.why ? words[node.why] : undefined);
  const coverage = (node: FlowNode) => (isPartial(node) && node.covered > 0 ? words.covers(percent(Math.min(0.99, node.covered))) : undefined);
  const value = (node: FlowNode) => (node.amount === undefined ? state(node)! : amount(node.amount));

  const at = nodes.findIndex((node) => idOf(node) === chosen);
  const node = nodes[at];
  const onKeyDown = (event: KeyboardEvent) => {
    const step = { ArrowUp: -1, ArrowLeft: -1, ArrowDown: 1, ArrowRight: 1 }[event.key];
    if (!step) return;
    event.preventDefault();
    setChosen(idOf(nodes[node ? Math.min(nodes.length - 1, Math.max(0, at + step)) : 0]!));
  };
  const notes = [
    stale ? fleetHeatmapStrings(locale).stale(formatDateTime(new Date(readAt).toISOString(), zone)) : undefined,
    ...nodes.map((n) => {
      const excess = flowExcess(n);
      if (excess !== undefined) return words.excess(n.name, amount(excess));
      return n.parts !== undefined && n.amount === undefined ? words.noTotal(n.name, amount(n.parts)) : undefined;
    }),
    ...nodes.map((n) => (n.why || coverage(n) ? `${n.name}: ${[state(n), coverage(n)].filter(Boolean).join(', ')}.` : undefined)),
  ].filter(Boolean);
  const heading = optString(widget.options, 'title') ?? nodes[0]!.name;
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: spaceVar(1), width: '100%', height: '100%', minHeight: 0 }}>
      {asTable ? (
        <div role="region" aria-label={heading} tabIndex={0} style={{ flex: 1, minHeight: 0, overflow: 'auto', fontSize: fontVar('xs') }}>
          <table style={{ width: '100%', borderCollapse: 'collapse' }}>
            <thead>
              <tr>
                {[words.entry, words.partOf].map((text) => <th key={text} scope="col" style={{ textAlign: 'start' }}>{text}</th>)}
                {[words.amount, words.shareHead, words.coverage].map((text) => <th key={text} scope="col" style={cell}>{text}</th>)}
              </tr>
            </thead>
            <tbody>
              {nodes.map((n) => (
                <tr key={idOf(n)} style={{ borderTop: `1px solid ${css('border')}` }}>
                  <th scope="row" style={{ textAlign: 'start', fontWeight: 400, paddingInlineStart: n.level * 10 }}>{label(n)}</th>
                  <td>{n.parent}</td>
                  <td style={cell}>{value(n)}</td>
                  <td style={cell}>{share(n)}</td>
                  <td style={cell}>{n.rest ? '' : percent(isPartial(n) ? Math.min(0.99, n.covered) : 1)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <>
          <Diagram nodes={nodes} chosen={chosen} onChoose={setChosen} onKeyDown={onKeyDown} heading={heading} detailId={detailId}
            text={(n) => [label(n), [value(n), share(n)].filter(Boolean).join(' · ')]} />
          <div id={detailId} aria-live="polite" style={{ ...note, color: css('foreground') }}>
            {node ? [label(node), value(node), share(node) && words.share(share(node)!, node.parent!), coverage(node)].filter(Boolean).join(' · ') : words.hint}
          </div>
        </>
      )}
      <div style={{ ...note, display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', gap: spaceVar(1) }}>
        <span role="status">{notes.join(' ')}</span>
        <TooltipButton onClick={() => setAsTable(!asTable)} style={{ fontSize: fontVar('xs'), padding: '1px 6px' }}>
          {asTable ? chart.showChart : chart.showTable}
        </TooltipButton>
      </div>
    </div>
  );
}

const BAR = 8;

function Diagram({ nodes, chosen, onChoose, onKeyDown, heading, detailId, text }: {
  nodes: readonly FlowNode[]; chosen: string | undefined; onChoose: (id: string) => void; onKeyDown: (event: KeyboardEvent) => void;
  heading: string; detailId: string; text: (node: FlowNode) => string[];
}) {
  // The hint and coverage notes can wrap. Measure the space flex leaves for the drawing.
  const [region, size] = useElementSize<HTMLDivElement>();
  const hatch = useId();
  const width = Math.max(200, size.width || 480);
  const { boxes, height } = flowLayout(nodes, size.height);
  const column = width / (Math.max(...nodes.map(({ level }) => level)) + 1);
  const choose = (event: SyntheticEvent) => {
    const id = (event.target as Element).closest('[data-flow]')?.getAttribute('data-flow');
    if (id != null) onChoose(id);
  };
  return (
    <div ref={region} role="region" aria-label={heading} aria-describedby={detailId} tabIndex={0} onKeyDown={onKeyDown}
      style={{ flex: 1, minHeight: 0, overflow: 'auto' }}>
      <div aria-hidden="true" onPointerOver={choose} onClick={choose} style={{ position: 'relative', width, height }}>
        <svg width={width} height={height} style={{ display: 'block' }}>
          <defs>
            <pattern id={hatch} width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
              <rect width="2" height="6" fill={css('muted-foreground')} />
            </pattern>
          </defs>
          {boxes.map(({ node, y, height: thick, fromY }) => {
            const id = idOf(node);
            const x = node.level * column;
            const drawn = Math.max(1.5, thick);
            // Nothing known, or only part of it: an outline in place of a solid flow.
            const open = !node.rest && (node.amount === undefined || isPartial(node));
            const fill = node.rest ? `url(#${hatch})` : css('primary');
            const left = x - column + BAR;
            const bend = (left + x) / 2;
            return (
              <g key={id} data-flow={id} data-flow-kind={node.rest ? 'rest' : open ? 'open' : 'known'}>
                {fromY !== undefined && (
                  <path d={`M${left} ${fromY} C${bend} ${fromY} ${bend} ${y} ${x} ${y} V${y + drawn} C${bend} ${y + drawn} ${bend} ${fromY + drawn} ${left} ${fromY + drawn} Z`}
                    fill={fill} fillOpacity={(id === chosen ? 0.55 : 0.28) * (open ? 0.5 : 1)}
                    stroke={open ? css('primary') : 'none'} strokeDasharray="4 3" />
                )}
                <rect x={x} y={y} width={BAR} height={drawn} fill={fill} fillOpacity={open ? 0.3 : 1}
                  stroke={id === chosen ? css('foreground') : css('primary')} strokeWidth={id === chosen ? 2 : open ? 1 : 0} strokeDasharray={open ? '3 2' : undefined} />
              </g>
            );
          })}
        </svg>
        {boxes.map(({ node, y, height: thick }) => {
          const id = idOf(node);
          const lines = text(node);
          return (
            <div key={id} data-flow={id} style={{
              position: 'absolute', left: node.level * column + BAR + 4, top: y + Math.max(0, Math.min(thick, height - y) / 2 - (thick >= 32 ? 15 : 8)),
              maxWidth: column - BAR - 8, fontSize: fontVar('xs'), lineHeight: '15px', color: css('foreground'),
              overflow: 'hidden', whiteSpace: 'nowrap', textOverflow: 'ellipsis',
            }}>
              {thick >= 32 ? <>{lines[0]}<br />{lines[1]}</> : lines.join(' · ')}
            </div>
          );
        })}
      </div>
    </div>
  );
}
