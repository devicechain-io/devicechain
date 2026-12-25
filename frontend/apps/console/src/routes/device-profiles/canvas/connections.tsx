// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The keyboard way to wire the rules canvas. Dragging a handle needs a pointer, so the selected
// node's panel lists every wire touching it with Remove, and offers Connect and Move as plain
// selects over exactly the connections the canvas itself accepts (isValidConnection), so the two
// ways to wire can never disagree about what is allowed.

import { useMemo } from 'react';
import type { Connection, Edge, Node } from '@xyflow/react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { FormField } from '@/components/ui/form-field';
import { Select, SelectItem } from '@/components/ui/select';
import '@/i18n/lazy/deviceProfiles';
import { NODE_CATALOG } from './model';
import type { CanvasNodeData } from './nodes';

interface Props {
  node: Node;
  nodes: Node[];
  edges: Edge[];
  isValid: (conn: Connection) => boolean;
  onAdd: (conn: Connection) => void;
  onRemove: (edgeId: string) => void;
  onMove: (edgeId: string, conn: Connection) => void;
}

const same = (a: Connection, e: Edge) =>
  a.source === e.source && a.target === e.target && a.sourceHandle === e.sourceHandle && a.targetHandle === e.targetHandle;

export function NodeConnections({ node, nodes, edges, isValid, onAdd, onRemove, onMove }: Props) {
  const { t } = useTranslation('deviceProfiles');

  // A node's name, or its kind; a second node of the same name or kind is told apart by position.
  const names = useMemo(() => {
    const base = (n: Node) => {
      const d = n.data as CanvasNodeData;
      const given = typeof d.config.name === 'string' ? d.config.name.trim() : '';
      return given || t(NODE_CATALOG[d.nodeType].labelKey);
    };
    const seen = new Map<string, number>();
    const total = new Map<string, number>();
    for (const n of nodes) total.set(base(n), (total.get(base(n)) ?? 0) + 1);
    const out = new Map<string, string>();
    for (const n of nodes) {
      const b = base(n);
      const k = (seen.get(b) ?? 0) + 1;
      seen.set(b, k);
      out.set(n.id, (total.get(b) ?? 0) > 1 ? `${b} (${k})` : b);
    }
    return out;
  }, [nodes, t]);
  const nameOf = (id: string) => names.get(id) ?? id;

  const portsOf = (n: Node, side: 'in' | 'out') => Object.keys(NODE_CATALOG[(n.data as CanvasNodeData).nodeType][side]);

  // Every connection that touches this node and that the canvas would accept, as a key a select can hold.
  const candidates = (opts: { sourceHandle?: string; targetHandle?: string; outbound: boolean }) => {
    const found: { key: string; label: string; conn: Connection }[] = [];
    for (const other of nodes) {
      if (other.id === node.id) continue;
      if (opts.outbound) {
        for (const p of portsOf(node, 'out')) {
          if (opts.sourceHandle && p !== opts.sourceHandle) continue;
          for (const q of portsOf(other, 'in')) {
            const conn: Connection = { source: node.id, sourceHandle: p, target: other.id, targetHandle: q };
            if (isValid(conn) && !edges.some((e) => same(conn, e))) {
              found.push({ key: `${p}>${other.id}:${q}`, label: t('canvasWireTo', { node: nameOf(other.id), port: q, from: p }), conn });
            }
          }
        }
      } else {
        for (const p of portsOf(other, 'out')) {
          for (const q of portsOf(node, 'in')) {
            if (opts.targetHandle && q !== opts.targetHandle) continue;
            const conn: Connection = { source: other.id, sourceHandle: p, target: node.id, targetHandle: q };
            if (isValid(conn) && !edges.some((e) => same(conn, e))) {
              found.push({ key: `${other.id}:${p}>${q}`, label: t('canvasWireFrom', { node: nameOf(other.id), port: p, to: q }), conn });
            }
          }
        }
      }
    }
    return found;
  };

  const touching = edges.filter((e) => e.source === node.id || e.target === node.id);
  const outgoing = candidates({ outbound: true });
  const incoming = candidates({ outbound: false });
  const all = [...outgoing, ...incoming];

  return (
    <section aria-labelledby="canvas-wires-heading" className="space-y-2 border-t pt-3" data-testid="canvas-wires">
      <h5 id="canvas-wires-heading" className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
        {t('canvasWiresHeading')}
      </h5>
      {touching.length === 0 ? (
        <p className="text-xs text-muted-foreground">{t('canvasWiresNone')}</p>
      ) : (
        <ul className="space-y-2">
          {touching.map((e) => {
            const outbound = e.source === node.id;
            const moves = candidates(
              outbound ? { outbound: true, sourceHandle: e.sourceHandle ?? undefined } : { outbound: false, targetHandle: e.targetHandle ?? undefined },
            );
            const description = t('canvasWireDescription', {
              from: nameOf(e.source),
              fromPort: e.sourceHandle,
              to: nameOf(e.target),
              toPort: e.targetHandle,
            });
            return (
              <li key={e.id} className="space-y-1 rounded-md border px-2 py-1.5 text-xs">
                <p>{description}</p>
                <div className="flex items-center gap-2">
                  {moves.length > 0 && (
                    <div className="min-w-0 flex-1">
                      <Select
                        value=""
                        placeholder={t('canvasWireMove')}
                        onChange={(key) => {
                          const pick = moves.find((m) => m.key === key);
                          if (pick) onMove(e.id, pick.conn);
                        }}
                      >
                        {moves.map((m) => (
                          <SelectItem key={m.key} value={m.key}>
                            {m.label}
                          </SelectItem>
                        ))}
                      </Select>
                    </div>
                  )}
                  <Button variant="ghost" size="sm" onClick={() => onRemove(e.id)} aria-label={t('canvasWireRemoveLabel', { description })}>
                    {t('canvasWireRemove')}
                  </Button>
                </div>
              </li>
            );
          })}
        </ul>
      )}
      {all.length > 0 && (
        <FormField label={t('canvasWireAdd')}>
          <Select
            value=""
            placeholder={t('canvasWireAddPlaceholder')}
            onChange={(key) => {
              const pick = all.find((c) => c.key === key);
              if (pick) onAdd(pick.conn);
            }}
          >
            {all.map((c) => (
              <SelectItem key={c.key} value={c.key}>
                {c.label}
              </SelectItem>
            ))}
          </Select>
        </FormField>
      )}
    </section>
  );
}
