// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The visual automation canvas editor (ADR-053 slice 9b). It authors a DetectionRule as a
// node graph: a Source, one condition node, and its REACT actions, wired by typed ports. It is
// the ceiling to the DetectionRuleForm's floor — both produce the SAME DetectionRule draft
// (Definition + the AuthoringGraph sidecar) and ride the same profile draft/publish/rollback
// host. The browser never authors the rules.Rule definition: the graph is compiled
// server-side (compileCanvas), which returns the definition to store and the diagnostics to
// show on nodes. A form-authored rule opens here via the pure reverse round-trip.
//
// Before a stored rule may be saved from here, the graph the editor opens with is compiled and
// must still carry everything the stored definition says (fidelity.ts). A rule the canvas cannot
// show in full opens with a notice and Save turned off — never a silent rewrite.

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { NodeConnections } from './connections';
import { Trans, useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import {
  ReactFlow,
  ReactFlowProvider,
  Background,
  Controls,
  addEdge,
  useEdgesState,
  useNodesState,
  type Connection,
  type Edge,
  type Node,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import { Plus, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { Input } from '@/components/ui/input';
import { FormField } from '@/components/ui/form-field';
import { TokenField } from '@/components/ui/token-field';
import { ENTITY_TYPE } from '@/lib/entity-types';
import { ErrorBanner } from '@/components/ui/error-banner';
import { Checkbox } from '@/components/ui/checkbox';
import { errMessage } from '@/routes/common';
import {
  createDetectionRule,
  updateDetectionRule,
  type DetectionRule,
  type DetectionRuleCreateRequest,
  type DetectionRuleUpdateRequest,
} from '@/lib/api/device-management';
import { paintDiagnostics } from './diagnostics';
import { ruleWarningText } from '@/lib/ruleWarnings';
import { compileCanvas, type CanvasCompileResult, type NodeTraceStep } from '@/lib/api/event-processing';
import {
  CONDITION_TYPES,
  NODE_CATALOG,
  defaultConfig,
  portTypeOf,
  type CanvasDefinition,
  type NodeConfig,
  type NodeType,
} from './model';
import { buildCanvasDefinition, graphFromDefinition } from './roundtrip';
import { allowsSave, openStoredRule, openWithoutCompile, type Fidelity, type Opened, type SeedCandidates } from './fidelity';
import { CanvasNodeView, type CanvasNodeData } from './nodes';
import { NodeInspector } from './inspector';
import { PreviewPanel } from './PreviewPanel';
import '@/i18n/lazy/deviceProfiles';

const nodeTypes = { dc: CanvasNodeView };

// One timeout for every compile this editor makes, so the open-time check and the debounced
// compile cannot drift apart on it.
const COMPILE_TIMEOUT_MS = 10000;
function compileWithTimeout(graph: string, profileToken: string): Promise<CanvasCompileResult> {
  return Promise.race([
    compileCanvas(graph, profileToken),
    new Promise<never>((_, rej) => setTimeout(() => rej(new Error('timeout')), COMPILE_TIMEOUT_MS)),
  ]);
}

// splitEndpoint parses a "nodeId:port" endpoint on its last colon (matches the Go/model form).
function splitEndpoint(s: string): [string, string] {
  const i = s.lastIndexOf(':');
  return i < 0 ? [s, ''] : [s.slice(0, i), s.slice(i + 1)];
}

// toReactFlow maps a CanvasDefinition to the editor's node/edge state.
function toReactFlow(def: CanvasDefinition): { nodes: Node[]; edges: Edge[] } {
  const nodes: Node[] = def.nodes.map((n) => ({
    id: n.id,
    type: 'dc',
    position: { x: n.ui?.x ?? 0, y: n.ui?.y ?? 0 },
    data: { nodeType: n.type, config: n.config } satisfies CanvasNodeData,
  }));
  const edges: Edge[] = def.edges.map((e, i) => {
    const [source, sourceHandle] = splitEndpoint(e.from);
    const [target, targetHandle] = splitEndpoint(e.to);
    return { id: `e-${i}-${source}-${target}`, source, sourceHandle, target, targetHandle };
  });
  return { nodes, edges };
}

// fromReactFlow maps the editor state back to a CanvasDefinition (with layout coords).
function fromReactFlow(nodes: Node[], edges: Edge[]): CanvasDefinition {
  return buildCanvasDefinition(
    nodes.map((n) => {
      const d = n.data as CanvasNodeData;
      return { id: n.id, type: d.nodeType, config: d.config, ui: { x: Math.round(n.position.x), y: Math.round(n.position.y) } };
    }),
    edges.map((e) => ({ from: `${e.source}:${e.sourceHandle ?? ''}`, to: `${e.target}:${e.targetHandle ?? ''}` })),
  );
}

// structuralKey is the compile-relevant fingerprint (node types + configs + wiring) — it
// EXCLUDES layout coords and diagnostics, so dragging a node or painting a diagnostic never
// triggers a recompile, only a real edit does.
function structuralKey(nodes: Node[], edges: Edge[]): string {
  return JSON.stringify({
    n: nodes.map((n) => ({ id: n.id, t: (n.data as CanvasNodeData).nodeType, c: (n.data as CanvasNodeData).config })),
    e: edges.map((e) => `${e.source}:${e.sourceHandle}->${e.target}:${e.targetHandle}`).sort(),
  });
}

// loneSource is the starting graph of a new rule: one profile-scoped Source.
function loneSource(profileToken: string): CanvasDefinition {
  return {
    schemaVersion: 1,
    nodes: [{ id: 'source', type: 'source', config: { scope: { kind: 'profile', profileToken } }, ui: { x: 40, y: 160 } }],
    edges: [],
  };
}

// seedCandidates resolves what a stored rule could open with: its stored AuthoringGraph if it
// was canvas-authored, and the reverse round-trip of its definition (always, because a stale
// graph falls back to it). Which one is used, and whether it may be saved, is fidelity.ts's call.
// `t` (deviceProfiles-scoped) is threaded into graphFromDefinition, which is a plain function and
// cannot call the translation hook itself.
function seedCandidates(entity: DetectionRule, profileToken: string, t: TFunction): SeedCandidates {
  let graph: CanvasDefinition | null = null;
  if (entity.authoringGraph) {
    try {
      const parsed = JSON.parse(entity.authoringGraph) as CanvasDefinition;
      // Require both arrays — an API-authored sidecar that satisfies the backend's
      // "JSON object" guard but lacks edges would otherwise crash toReactFlow (L3).
      if (parsed && Array.isArray(parsed.nodes) && Array.isArray(parsed.edges)) graph = parsed;
    } catch {
      // fall through to synthesis
    }
  }
  const stored = entity.definition ?? '';
  const { graph: synthesized, error } = graphFromDefinition(stored, profileToken, t);
  return { stored, graph, synthesized, synthesisError: synthesized ? null : (error ?? t('canvasErrorNotRuleObject')) };
}

// conditionMeta pulls the rule-level name/description off the single condition node, for the
// DetectionRule entity fields (the definition carries its own copy; they must agree).
function conditionMeta(nodes: Node[]): { name?: string; description?: string } {
  const cond = nodes.find((n) => NODE_CATALOG[(n.data as CanvasNodeData).nodeType]?.category === 'condition');
  const cfg = (cond?.data as CanvasNodeData | undefined)?.config ?? {};
  return {
    name: typeof cfg.name === 'string' && cfg.name.trim() ? cfg.name.trim() : undefined,
    description: typeof cfg.description === 'string' && cfg.description.trim() ? cfg.description.trim() : undefined,
  };
}

function CanvasEditorInner({
  profileToken,
  entity,
  onDone,
  opened,
  onRetry,
}: {
  profileToken: string;
  entity?: DetectionRule;
  onDone: (message: string) => void;
  opened: Opened<CanvasCompileResult>;
  onRetry: () => void;
}) {
  const { t } = useTranslation('deviceProfiles');
  const editing = entity != null;
  const { fidelity } = opened;
  // The seed is fixed for this mount (useNodesState only ever reads the first one anyway). When the
  // open-time check already compiled it, its diagnostics are painted from that result.
  const [seed] = useState(() => {
    const rf = toReactFlow(opened.graph);
    const byNode = paintDiagnostics(opened.compiled?.diagnostics ?? [], t);
    return {
      nodes: rf.nodes.map((n) => (byNode.has(n.id) ? { ...n, data: { ...(n.data as CanvasNodeData), ...byNode.get(n.id) } } : n)),
      edges: rf.edges,
    };
  });
  const [nodes, setNodes, onNodesChange] = useNodesState(seed.nodes);
  const [edges, setEdges, onEdgesChange] = useEdgesState(seed.edges);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  // The per-node trace of the firing an author selected in the preview panel (slice 9e); null = no
  // overlay. Painted onto the nodes below.
  const [trace, setTrace] = useState<NodeTraceStep[] | null>(null);

  const [token, setToken] = useState(entity?.token ?? '');
  const [enabled, setEnabled] = useState(entity?.enabled ?? true);
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // forKey stamps the structural key the result was compiled FOR, so Save can require the
  // result to match the CURRENT graph — otherwise a stale definition (from a compile that is
  // still in flight, or a still-good previous result kept during a re-check) could be stored
  // alongside a newer graph, the exact definition/graph divergence the design prevents (H1).
  //
  // When the open-time check compiled the seed, that result IS the compile of the current graph,
  // so it starts as the finished result and the first debounced compile is skipped (below).
  const [seedKey] = useState(() => structuralKey(seed.nodes, seed.edges));
  const [compile, setCompile] = useState<{ status: 'idle' | 'checking' | 'done'; result: CanvasCompileResult | null; forKey: string | null }>(() =>
    opened.compiled ? { status: 'done', result: opened.compiled, forKey: seedKey } : { status: 'idle', result: null, forKey: null },
  );
  const precompiledKey = useRef<string | null>(opened.compiled ? seedKey : null);

  const idSeq = useRef(1);
  const newId = (type: NodeType): string => {
    // Zero-pad the sequence so ids sort in creation order lexicographically — the server
    // orders a rule's actions by sorting node ids, so `action-0012` must sort after
    // `action-0003`, not before `action-2` (L4).
    const mk = () => `${type}-${String(idSeq.current++).padStart(4, '0')}`;
    let id = mk();
    const existing = new Set(nodes.map((n) => n.id));
    while (existing.has(id)) id = mk();
    return id;
  };

  // The current canvas document (with layout), kept in a ref so the debounced compile reads
  // the latest without being a dependency (only a structural change re-arms the timer).
  const canvasDef = useMemo(() => fromReactFlow(nodes, edges), [nodes, edges]);
  const canvasDefRef = useRef(canvasDef);
  canvasDefRef.current = canvasDef;
  const key = useMemo(() => structuralKey(nodes, edges), [nodes, edges]);

  // Debounced server-authoritative compile: paints diagnostics on nodes and captures the
  // compiled definition. A transport failure degrades to no-feedback (like the form's inline
  // check) rather than blocking authoring.
  useEffect(() => {
    // The open-time check already compiled exactly this graph: do not ask again.
    const precompiled = precompiledKey.current === key;
    precompiledKey.current = null;
    if (precompiled) return;
    let cancelled = false;
    setCompile((c) => ({ status: 'checking', result: c.result, forKey: c.forKey }));
    const timer = setTimeout(async () => {
      try {
        const res = await compileWithTimeout(JSON.stringify(canvasDefRef.current), profileToken);
        if (cancelled) return;
        setCompile({ status: 'done', result: res, forKey: key });
        const byNode = paintDiagnostics(res.diagnostics, t);
        setNodes((ns) =>
          ns.map((n) => {
            const diagnostic = byNode.get(n.id)?.diagnostic;
            const warning = byNode.get(n.id)?.warning;
            const d = n.data as CanvasNodeData;
            return d.diagnostic === diagnostic && d.warning === warning ? n : { ...n, data: { ...d, diagnostic, warning } };
          }),
        );
      } catch {
        if (!cancelled) setCompile({ status: 'idle', result: null, forKey: key });
      }
    }, 400);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [key, profileToken, setNodes, t]);

  // Paint the selected firing's per-node trace (slice 9e) onto the canvas: each node carries its
  // disposition for that firing (source delivered · condition raised/resolved · branch passed/blocked ·
  // action raised/sent/cleared/skipped/inert), for an at-a-glance "what did THIS event do" overlay.
  // Clears when trace is null (the panel deselected, ran again, or the graph was edited). The trace
  // fields are excluded from structuralKey, so painting never arms a recompile — same discipline as
  // the diagnostic paint above.
  useEffect(() => {
    const byNode = new Map<string, { disposition: string; detail?: string }>();
    if (trace) for (const s of trace) byNode.set(s.nodeId, { disposition: s.disposition, detail: s.detail ?? undefined });
    setNodes((ns) =>
      ns.map((n) => {
        const t = byNode.get(n.id);
        const d = n.data as CanvasNodeData;
        if (d.traceDisposition === t?.disposition && d.traceDetail === t?.detail) return n;
        return { ...n, data: { ...d, traceDisposition: t?.disposition, traceDetail: t?.detail } };
      }),
    );
  }, [trace, setNodes]);

  const isValidConnection = useCallback(
    (conn: Connection | Edge): boolean => {
      const src = nodes.find((n) => n.id === conn.source);
      const tgt = nodes.find((n) => n.id === conn.target);
      if (!src || !tgt || !conn.sourceHandle || !conn.targetHandle) return false;
      // Reject a self-loop up front (the branch is the first node with same-typed in+out ports, so
      // branch:out→branch:in would otherwise pass the port-type check). The server's detectCycle
      // rejects any cycle authoritatively; this just spares the round-trip for the locally-obvious case.
      if (conn.source === conn.target) return false;
      const st = portTypeOf((src.data as CanvasNodeData).nodeType, conn.sourceHandle, true);
      const tt = portTypeOf((tgt.data as CanvasNodeData).nodeType, conn.targetHandle, false);
      return st !== null && st === tt;
    },
    [nodes],
  );

  const onConnect = useCallback(
    (conn: Connection) => setEdges((eds) => addEdge({ ...conn, id: `e-${conn.source}-${conn.target}-${conn.sourceHandle}` }, eds)),
    [setEdges],
  );

  const addNode = (type: NodeType) => {
    const id = newId(type);
    const spread = nodes.length;
    // Lay a new node in its lane by category: source · compute · condition · branch · action,
    // left→right, matching the DETECT→REACT flow (a compute feeds a condition/branch from the left;
    // a branch sits between the condition and the action it gates).
    const cat = NODE_CATALOG[type].category;
    const x = cat === 'source' ? 40 : cat === 'compute' ? 180 : cat === 'condition' ? 320 : cat === 'branch' ? 500 : 700;
    setNodes((ns) => [
      ...ns,
      {
        id,
        type: 'dc',
        position: { x, y: 60 + spread * 30 },
        data: { nodeType: type, config: defaultConfig(type, profileToken) } satisfies CanvasNodeData,
      },
    ]);
    setSelectedId(id);
  };

  const removeSelected = () => {
    if (!selectedId) return;
    setEdges((eds) => eds.filter((e) => e.source !== selectedId && e.target !== selectedId));
    setNodes((ns) => ns.filter((n) => n.id !== selectedId));
    setSelectedId(null);
  };

  const updateConfig = (id: string, config: NodeConfig) =>
    setNodes((ns) => ns.map((n) => (n.id === id ? { ...n, data: { ...(n.data as CanvasNodeData), config } } : n)));

  const selected = nodes.find((n) => n.id === selectedId);
  const result = compile.result;
  // The result must be the FINISHED compile of the CURRENT graph (forKey === key) — not a
  // still-good previous result kept during a re-check, and not an in-flight one — so Save can
  // never store a definition that doesn't match what is on the canvas (H1).
  const fresh = compile.status === 'done' && compile.forKey === key;
  // An existing rule additionally needs a fidelity verdict that permits a save: anything else
  // means the save would replace the stored rule with something nobody confirmed represents it.
  // A number box holding text that is not a number leaves the node on its previous number, so
  // Save waits until it is fixed instead of storing the number the person has replaced.
  const numbers = useNumberValidity();
  const canSave = fresh && !!result?.ok && (editing ? allowsSave(fidelity) : token.trim().length > 0) && !busy && !numbers.unreadable;

  const save = async () => {
    if (!fresh || !result?.ok || !result.definition || numbers.unreadable) return;
    // A second, independent guard: a disabled button is not an authorization check. No UI path
    // reaches this line with a refusing verdict today; it is here so one added later cannot.
    if (editing && !allowsSave(fidelity)) return;
    setFormError(null);
    setBusy(true);
    try {
      const meta = conditionMeta(nodes);
      const edited = {
        authoredVia: 'CANVAS' as const,
        deviceProfileToken: profileToken,
        name: meta.name ?? null,
        description: meta.description ?? null,
        definition: result.definition,
        authoringGraph: JSON.stringify(fromReactFlow(nodes, edges)),
        enabled,
      };
      if (editing) {
        // The name and description are COLUMNS as well as definition fields, and an API-created
        // rule can carry a column value its definition does not (the canvas shows the
        // definition's). Under the partial update an omitted field keeps its value, so they are
        // sent only when edited here — sending the seed's empty value back would clear the column.
        const seedMeta = conditionMeta(seed.nodes);
        const { name, description, ...rest } = edited;
        const update: DetectionRuleUpdateRequest = { ...rest };
        if (meta.name !== seedMeta.name) update.name = name;
        if (meta.description !== seedMeta.description) update.description = description;
        // 🔴 THE GROUP SCOPE IS PRESERVED BY NOT BEING NAMED. It lives in columns rather
        // than in the canvas graph, and this editor has no control that edits it — the
        // Form tab authors it. Under the full replace this save had to echo the stored
        // scope back verbatim or a canvas save would silently turn a group-scoped rule
        // profile-wide; under the partial update the safe thing and the simple thing are
        // the same, and the echo is the version with a stale-read race in it. metadata is
        // left alone for the same reason.
        await updateDetectionRule(entity.token, update);
        onDone(t('canvasRuleUpdated', { token: entity.token }));
      } else {
        // A create names everything, because there is nothing yet to leave alone. A rule
        // authored on the canvas starts unscoped; the Form tab is where a scope is added.
        const created: Required<DetectionRuleCreateRequest> = {
          token: token.trim(),
          ...edited,
          metadata: null,
          entityGroupToken: null,
          entityGroupVersion: null,
        };
        await createDetectionRule(created);
        onDone(t('canvasRuleCreated', { token: created.token }));
      }
    } catch (err) {
      setFormError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  // Graph-level diagnostics (no node to pin them to) surface in the side panel.
  // Warnings with no node (advisory, the graph still compiled) show beside them, in amber.
  const graphErrors = (result?.diagnostics ?? []).filter((d) => !d.nodeId && d.severity !== 'warning');
  const graphWarnings = (result?.diagnostics ?? []).filter((d) => !d.nodeId && d.severity === 'warning');

  return (
    <NumberValidityScope validity={numbers}>
    <div className="flex flex-col gap-4" data-console-shortcuts="editor">
      {formError && <ErrorBanner message={formError} onDismiss={() => setFormError(null)} />}
      <FidelityNotice fidelity={fidelity} onRetry={onRetry} />

      <div className="flex flex-wrap items-end justify-between gap-3">
        <FormField label={t('canvasTokenLabel')} htmlFor="canvas-token" description={editing ? t('canvasTokenDescription') : undefined}>
          {editing ? (
            <Input id="canvas-token" value={token} disabled />
          ) : (
            <TokenField id="canvas-token" entityType={ENTITY_TYPE.detectionRule} value={token} onChange={setToken} seed={conditionMeta(nodes).name ?? ''} placeholder={t('canvasTokenPlaceholder')} />
          )}
        </FormField>
        <label className="flex items-center gap-2 pb-2 text-sm">
          <Checkbox checked={enabled} onCheckedChange={(c) => setEnabled(c === true)} />
          {t('common:enabled')}
        </label>
        <div className="flex items-center gap-3 pb-1">
          <CompileStatus status={compile.status} result={result} />
          <Button onClick={save} loading={busy} disabled={!canSave}
            disabledReason={numbers.unreadable ? t('common:numberFieldsUnreadable') : null}>
            {editing ? t('common:saveChanges') : t('canvasCreateRule')}
          </Button>
        </div>
      </div>
      {entity?.entityGroupToken && (
        <p className="text-xs text-muted-foreground">
          <Trans
            t={t}
            i18nKey="canvasScopedToGroup"
            values={{ token: entity.entityGroupToken, version: entity.entityGroupVersion }}
            components={{ mono: <span className="font-medium" /> }}
          />
        </p>
      )}

      <div className="flex flex-wrap items-center gap-2 rounded-md border bg-muted/30 p-2">
        <span className="text-xs font-medium text-muted-foreground">{t('canvasAddLabel')}</span>
        {/* eslint-disable-next-line i18next/no-literal-string -- 'source' is the NodeType discriminant, not user text. */}
        <Button variant="outline" size="sm" onClick={() => addNode('source')}>
          <Plus size={14} /> {t('nodeSource')}
        </Button>
        {CONDITION_TYPES.map((condType) => (
          <Button key={condType} variant="outline" size="sm" onClick={() => addNode(condType)}>
            {t(NODE_CATALOG[condType].labelKey)}
          </Button>
        ))}
        {/* eslint-disable-next-line i18next/no-literal-string -- 'compute' is the NodeType discriminant, not user text. */}
        <Button variant="outline" size="sm" onClick={() => addNode('compute')}>
          <Plus size={14} /> {t('nodeCompute')}
        </Button>
        {/* eslint-disable-next-line i18next/no-literal-string -- 'branch' is the NodeType discriminant, not user text. */}
        <Button variant="outline" size="sm" onClick={() => addNode('branch')}>
          <Plus size={14} /> {t('nodeBranch')}
        </Button>
        {/* eslint-disable-next-line i18next/no-literal-string -- 'action' is the NodeType discriminant, not user text. */}
        <Button variant="outline" size="sm" onClick={() => addNode('action')}>
          <Plus size={14} /> {t('nodeAction')}
        </Button>
      </div>

      <div className="flex gap-4" style={{ height: 520 }}>
        <div className="flex-1 overflow-hidden rounded-md border">
          <ReactFlow
            nodes={nodes}
            edges={edges}
            nodeTypes={nodeTypes}
            onNodesChange={onNodesChange}
            onEdgesChange={onEdgesChange}
            onConnect={onConnect}
            isValidConnection={isValidConnection}
            onNodeClick={(_, n) => setSelectedId(n.id)}
            onPaneClick={() => setSelectedId(null)}
            onNodesDelete={(deleted) => {
              if (deleted.some((n) => n.id === selectedId)) setSelectedId(null);
            }}
            fitView
            proOptions={{ hideAttribution: true }}
          >
            <Background />
            <Controls />
          </ReactFlow>
        </div>

        <aside className="w-80 shrink-0 overflow-y-auto rounded-md border p-3">
          {selected ? (
            <div className="space-y-3">
              <div className="flex items-center justify-between">
                <h4 className="text-sm font-semibold">{t(NODE_CATALOG[(selected.data as CanvasNodeData).nodeType].labelKey)}</h4>
                {(selected.data as CanvasNodeData).nodeType !== 'source' && (
                  <Button variant="ghost" size="sm" onClick={removeSelected} aria-label={t('canvasRemoveNodeTitle')} tooltip={t('canvasRemoveNodeTitle')}>
                    <Trash2 size={14} />
                  </Button>
                )}
              </div>
              {(selected.data as CanvasNodeData).diagnostic && (
                <p className="rounded-md border border-destructive/50 bg-destructive/10 px-2 py-1.5 text-xs text-destructive">
                  {(selected.data as CanvasNodeData).diagnostic}
                </p>
              )}
              {!(selected.data as CanvasNodeData).diagnostic && (selected.data as CanvasNodeData).warning && (
                <p
                  data-testid="node-warning"
                  className="rounded-md border border-amber-500/50 bg-amber-500/10 px-2 py-1.5 text-xs text-amber-700 dark:text-amber-500"
                >
                  {(selected.data as CanvasNodeData).warning}
                </p>
              )}
              <NodeInspector
                // Key by node id so per-field local state (e.g. the headers editor's
                // raw text) resets when a different node is selected.
                key={selected.id}
                type={(selected.data as CanvasNodeData).nodeType}
                config={(selected.data as CanvasNodeData).config}
                onChange={(config) => updateConfig(selected.id, config)}
              />
              <NodeConnections
                node={selected}
                nodes={nodes}
                edges={edges}
                isValid={isValidConnection}
                onAdd={onConnect}
                onRemove={(id) => setEdges((eds) => eds.filter((e) => e.id !== id))}
                onMove={(id, conn) =>
                  setEdges((eds) =>
                    addEdge({ ...conn, id: `e-${conn.source}-${conn.target}-${conn.sourceHandle}` }, eds.filter((e) => e.id !== id)),
                  )
                }
              />
            </div>
          ) : (
            <div className="space-y-3 text-sm text-muted-foreground">
              <p>{t('canvasEmptySelectionHint')}</p>
              {graphErrors.length > 0 && (
                <ul className="space-y-1">
                  {graphErrors.map((d, i) => (
                    <li key={i} className="rounded-md border border-destructive/50 bg-destructive/10 px-2 py-1.5 text-xs text-destructive">
                      {d.message}
                    </li>
                  ))}
                </ul>
              )}
              {graphWarnings.length > 0 && (
                <ul className="space-y-1" data-testid="graph-warnings">
                  {graphWarnings.map((d, i) => (
                    <li key={i} className="rounded-md border border-amber-500/50 bg-amber-500/10 px-2 py-1.5 text-xs text-amber-700 dark:text-amber-500">
                      {ruleWarningText(t, d)}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}
        </aside>
      </div>

      {/* Replay-preview: run the current draft against history (ADR-053 slice 9d). Gated on a fresh,
          successful compile — the same forKey===key freshness Save uses, so the previewed graph is
          exactly what is on the canvas; structuralKey lets the panel invalidate a stale result when
          the graph is edited. The reason string drives an accurate disabled tooltip. */}
      <PreviewPanel
        graph={JSON.stringify(canvasDef)}
        profileToken={profileToken}
        structuralKey={key}
        notReadyReason={!fresh ? t('canvasWaitingForCompiler') : !result?.ok ? t('canvasFixCompileErrors') : null}
        onTrace={setTrace}
      />
    </div>
    </NumberValidityScope>
  );
}

function CompileStatus({ status, result }: { status: 'idle' | 'checking' | 'done'; result: CanvasCompileResult | null }) {
  const { t } = useTranslation('deviceProfiles');
  if (status === 'checking') return <span className="text-xs text-muted-foreground">{t('canvasChecking')}</span>;
  if (!result) return null;
  if (result.ok) {
    return (
      <span className="text-xs text-success">
        {typeof result.estimatedCost === 'number' ? t('canvasCompilesWithCost', { cost: result.estimatedCost }) : t('canvasCompiles')}
      </span>
    );
  }
  return <span className="text-xs text-destructive">{t('canvasNotValidYet')}</span>;
}

// FidelityNotice explains a verdict from the open-time check. A refusing verdict is an alert and
// is not dismissible: dismissing it would not re-enable Save, and would hide the only explanation
// of why Save is off. The two verdicts that allow a save get a status note instead.
function FidelityNotice({ fidelity, onRetry }: { fidelity: Fidelity; onRetry: () => void }) {
  const { t } = useTranslation('deviceProfiles');
  let text: string | null = null;
  switch (fidelity.kind) {
    case 'unrepresentable':
      text = t('canvasFidelityUnrepresentable', { reason: fidelity.reason });
      break;
    case 'lossy':
      text = t('canvasFidelityLossy');
      break;
    case 'staleLayout':
      text = t('canvasFidelityStaleLayout');
      break;
    case 'uncompilable':
      text = t('canvasFidelityUncompilable');
      break;
    case 'unverified':
      text = t('canvasFidelityUnverified');
      break;
    case 'relaid':
      text = t('canvasFidelityRelaid');
      break;
    case 'uncompilableGraph':
      text = t('canvasFidelityUncompilableGraph');
      break;
    case 'new':
    case 'faithful':
      break;
  }
  if (text == null) return null;
  const blocking = !allowsSave(fidelity);
  return (
    <div
      role={blocking ? 'alert' : 'status'}
      className={
        blocking
          ? 'flex items-start justify-between gap-3 rounded-md border border-amber-500/50 bg-amber-500/10 px-3 py-2 text-sm text-amber-700 dark:text-amber-400'
          : 'flex items-start justify-between gap-3 rounded-md border bg-muted/30 px-3 py-2 text-sm text-muted-foreground'
      }
    >
      <span>{text}</span>
      {fidelity.kind === 'unverified' && (
        <Button variant="outline" size="sm" onClick={onRetry}>
          {t('canvasFidelityRetry')}
        </Button>
      )}
    </div>
  );
}

// CanvasOpen runs the open-time fidelity check for a stored rule, then mounts the editor with the
// graph it chose and its verdict. The candidates are frozen at mount: fidelity is a property of
// the stored bytes as they were opened, and a refetched entity must not re-judge a graph that is
// not the one on screen. The editor is held back until the verdict is in because the verdict can
// choose WHICH graph opens (a stale saved graph is replaced by a fresh layout of the definition).
// "Check again" re-runs the check and remounts the editor.
function CanvasOpen({ profileToken, entity, onDone }: { profileToken: string; entity?: DetectionRule; onDone: (message: string) => void }) {
  const { t } = useTranslation('deviceProfiles');
  const [candidates] = useState(() => (entity ? seedCandidates(entity, profileToken, t) : null));
  const [blank] = useState(() => loneSource(profileToken));
  const [attempt, setAttempt] = useState(0);
  const [opened, setOpened] = useState<Opened<CanvasCompileResult> | null>(() =>
    candidates == null ? { graph: blank, fidelity: { kind: 'new' }, compiled: null } : openWithoutCompile(candidates, blank),
  );

  useEffect(() => {
    if (candidates == null || openWithoutCompile(candidates, blank)) return;
    let cancelled = false;
    setOpened(null);
    void openStoredRule(candidates, blank, (g) => compileWithTimeout(JSON.stringify(g), profileToken)).then((o) => {
      if (!cancelled) setOpened(o);
    });
    return () => {
      cancelled = true;
    };
  }, [candidates, blank, profileToken, attempt]);

  if (opened == null) return <p className="text-sm text-muted-foreground">{t('canvasFidelityChecking')}</p>;
  return (
    <CanvasEditorInner
      key={attempt}
      profileToken={profileToken}
      entity={entity}
      onDone={onDone}
      opened={opened}
      onRetry={() => setAttempt((n) => n + 1)}
    />
  );
}

// CanvasEditor is the exported entry — it provides the @xyflow/react context the editor needs.
export function CanvasEditor(props: { profileToken: string; entity?: DetectionRule; onDone: (message: string) => void }) {
  return (
    <ReactFlowProvider>
      <CanvasOpen {...props} />
    </ReactFlowProvider>
  );
}
