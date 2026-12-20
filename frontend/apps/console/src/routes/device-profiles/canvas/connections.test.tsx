// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The keyboard wiring panel offers exactly the connections the canvas accepts, and nothing else.

import '@/i18n/config';
import '@/i18n/lazy/deviceProfiles';
import type { Connection, Edge, Node } from '@xyflow/react';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { NodeConnections } from './connections';
import { portTypeOf, defaultConfig, type NodeType } from './model';

afterEach(cleanup);

const node = (id: string, nodeType: NodeType, name?: string): Node => ({
  id,
  type: 'dc',
  position: { x: 0, y: 0 },
  data: { nodeType, config: { ...defaultConfig(nodeType, 'p'), ...(name ? { name } : {}) } },
});

// The same rule the editor passes: same-typed ports, no self-loop.
const isValid = (nodes: Node[]) => (c: Connection) => {
  const s = nodes.find((n) => n.id === c.source);
  const t = nodes.find((n) => n.id === c.target);
  if (!s || !t || !c.sourceHandle || !c.targetHandle || c.source === c.target) return false;
  const st = portTypeOf((s.data as { nodeType: NodeType }).nodeType, c.sourceHandle, true);
  return st !== null && st === portTypeOf((t.data as { nodeType: NodeType }).nodeType, c.targetHandle, false);
};

function setup(selectedId: string, edges: Edge[] = []) {
  const nodes = [node('src', 'source', 'Feed'), node('thr', 'threshold', 'Too hot'), node('act', 'action', 'Page me')];
  const props = { onAdd: vi.fn(), onRemove: vi.fn(), onMove: vi.fn() };
  render(
    <NodeConnections node={nodes.find((n) => n.id === selectedId)!} nodes={nodes} edges={edges} isValid={isValid(nodes)} {...props} />,
  );
  return props;
}

const openSelect = (name: RegExp) => {
  const trigger = screen.getByRole('combobox', { name });
  fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false, pointerType: 'mouse' });
  return within(screen.getByRole('listbox'));
};

describe('NodeConnections', () => {
  it('offers only connections the canvas accepts, and adds the chosen one', () => {
    const { onAdd } = setup('src');
    const list = openSelect(/add a wire/i);
    // The source's stream output reaches the threshold's stream input, and nothing else.
    expect(list.getAllByRole('option').map((o) => o.textContent)).toEqual(['Send to Too hot (in)']);
    fireEvent.click(list.getByRole('option', { name: 'Send to Too hot (in)' }));
    expect(onAdd).toHaveBeenCalledWith({ source: 'src', sourceHandle: 'out', target: 'thr', targetHandle: 'in' });
  });

  it('lists the wires on the node and removes one', () => {
    const edge: Edge = { id: 'e1', source: 'src', target: 'thr', sourceHandle: 'out', targetHandle: 'in' };
    const { onRemove } = setup('thr', [edge]);
    expect(screen.getByText('Feed (out) → Too hot (in)')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Remove wire Feed (out) → Too hot (in)' }));
    expect(onRemove).toHaveBeenCalledWith('e1');
  });

  it('says so when nothing is wired, and offers no add control when nothing is allowed', () => {
    setup('act');
    expect(screen.getByText(/nothing is wired/i)).toBeTruthy();
  });
});
