// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations against the event-processing service. Its one console-facing
// surface is the DETECT rule compiler validation gate (ADR-051 / ADR-044): the console
// authoring form calls it to show a rule's compile/cost/type diagnostics inline BEFORE the
// profile publish re-validates the frozen snapshot authoritatively. It is the single-homed
// authority for rule structure — device-management stores the rule blob opaquely and never
// parses the taxonomy, so this is where a bad rule is actually caught.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/event-processing';
import { refusedAsUnserved, servedAfterUpgrade, unservedField } from './rolling-upgrade';
import type {
  GateCrossingsQuery,
  LiveAverageUsageQuery,
  RuleHealthQuery,
  DetectionStreamSubscription,
  CompileCanvasQuery,
  PreviewRuleQuery,
  DraftDetectionRuleFromTextMutation,
  MetricHintInput,
  PreviewMetricInput,
} from '@/gql/event-processing/graphql';

const VALIDATE_DETECTION_RULES = graphql(`
  query ValidateDetectionRules($rules: [DetectionRuleInput!]!) {
    validateDetectionRules(rules: $rules) {
      valid
      errors {
        index
        token
        message
      }
      warnings {
        code
        params
        message
      }
    }
  }
`);

// The same gate, with the profile's metric types so a rule naming a STRING metric is warned about.
// A separate document, not an optional variable on the first: a server that predates the argument
// rejects a document that declares a type it does not know, so the plain one stays what it was.
const VALIDATE_DETECTION_RULES_WITH_METRICS = graphql(`
  query ValidateDetectionRulesWithMetrics($rules: [DetectionRuleInput!]!, $metrics: [DetectionMetricInput!]) {
    validateDetectionRules(rules: $rules, metrics: $metrics) {
      valid
      errors {
        index
        token
        message
      }
      warnings {
        code
        params
        message
      }
    }
  }
`);

// An event-processing older than the argument (mid-upgrade, an old pod can answer) refuses the
// whole document. The rule is then validated without the types, as it was before them: the STRING
// warning is the only thing they add, and the compile result is the same.
const METRICS_ARGUMENT_REFUSAL = [
  /Unknown argument "metrics" on field "(Query\.)?validateDetectionRules"/,
  /Unknown type "DetectionMetricInput"/,
];

async function validateWithMetrics(rules: { token: string; definition: string; groupScoped: boolean }[], metrics: ProfileMetric[]) {
  try {
    return (await gql('event-processing', VALIDATE_DETECTION_RULES_WITH_METRICS, { rules, metrics })).validateDetectionRules;
  } catch (err) {
    if (!refusedAsUnserved(err, METRICS_ARGUMENT_REFUSAL)) throw err;
  }
  return (await gql('event-processing', VALIDATE_DETECTION_RULES, { rules })).validateDetectionRules;
}

// A metric of the profile the rule belongs to, as the gate needs it.
export interface ProfileMetric {
  key: string;
  dataType: string;
}

// The outcome of validating one rule: ok, or the compiler's console-surfaceable reason.
export interface RuleValidation {
  ok: boolean;
  message: string | null;
  // Advisory findings on a rule that compiled. They never make `ok` false: the rule is accepted
  // and evaluates as written. Render them with ruleWarningText, which localises by code.
  warnings: RuleWarning[];
}

// A non-fatal authoring finding. `code` + `params` are the stable contract the console localises
// from; `message` is the server's English fallback for a code this build does not know.
export interface RuleWarning {
  code: string;
  params: string[];
  message: string;
}

// validateDetectionRule compiles + cost-gates a single rule definition through the batch
// gate and collapses the result to one diagnostic. `token` anchors the compiler's error
// messages; the definition is the opaque rules.Rule JSON string the form emits. It is pure
// validation (no state is read or written), so it is safe to call repeatedly / debounced.
export async function validateDetectionRule(
  token: string,
  definition: string,
  groupScoped = false,
  metrics: ProfileMetric[] = [],
): Promise<RuleValidation> {
  // groupScoped lets the gate reject a scope on an unsupported kind (absence/correlation)
  // inline (ADR-062 S4), so the author sees it in the editor, not only at publish.
  const rules = [{ token, definition, groupScoped }];
  // The types are sent only when a STRING metric exists: that is the one case they change the answer
  // for, and a profile without one validates exactly as it always did, even against a server that
  // does not know the argument yet.
  const result = metrics.some((m) => m.dataType === 'STRING')
    ? await validateWithMetrics(rules, metrics)
    : (await gql('event-processing', VALIDATE_DETECTION_RULES, { rules })).validateDetectionRules;
  const warnings = result.warnings.map((w) => ({ code: w.code, params: w.params, message: w.message }));
  if (result.valid) return { ok: true, message: null, warnings };
  return { ok: false, message: result.errors[0]?.message ?? 'The rule did not compile.', warnings: [] };
}

// ── Canvas compile (ADR-053 slice 9b) ─────────────────────────────────────
// The server-authoritative graph→schema pass: the console editor sends its opaque
// CanvasDefinition JSON and gets back the compiled rules.Rule definition (byte-identical
// to the equivalent form rule), a predicate cost estimate, and node-anchored diagnostics.
// The browser NEVER authors the definition directly — it holds the graph and shows
// diagnostics on nodes; this is the only place a canvas becomes a runnable rule.

const COMPILE_CANVAS = graphql(`
  query CompileCanvas($graph: String!, $profileToken: String!) {
    compileCanvas(graph: $graph, profileToken: $profileToken) {
      ok
      definition
      estimatedCost
      diagnostics {
        nodeId
        severity
        message
        code
        params
      }
    }
  }
`);

export type CanvasCompileResult = CompileCanvasQuery['compileCanvas'];
export type CanvasDiagnostic = CanvasCompileResult['diagnostics'][number];

// compileCanvas lowers a CanvasDefinition (opaque JSON string) to its DETECT rule definition,
// scoped to the profile. It never throws for a compile rejection — that comes back as
// ok:false + diagnostics; it throws only on a transport/auth failure (which the caller may
// swallow to degrade to no-feedback, like the form's inline validation).
export async function compileCanvas(graph: string, profileToken: string): Promise<CanvasCompileResult> {
  const data = await gql('event-processing', COMPILE_CANVAS, { graph, profileToken });
  return data.compileCanvas;
}

// ── NL draft (ADR-056 slice 1 — the third authoring door) ─────────────────
// Turn a plain-language description into a compiling DETECT rule draft. The AI only PROPOSES
// a candidate string; the server runs it through the SAME rules.Compile firewall the form and
// canvas doors use (AI proposes, the compiler disposes — it never sits in the replay-correct
// path). The console hands the returned `definition` to the form for the human to review and
// save through the normal create door — this call persists nothing. External routing is a
// per-tenant, fail-closed opt-in: with no granted/consented model it returns unavailable=true
// (never a hard error). Non-idempotent (spends inference budget) → modeled as a mutation.
const DRAFT_DETECTION_RULE_FROM_TEXT = graphql(`
  mutation DraftDetectionRuleFromText($input: DraftRuleFromTextInput!) {
    draftDetectionRuleFromText(input: $input) {
      ok
      definition
      estimatedCost
      model
      provider
      attempts
      rawCandidate
      diagnostics {
        field
        message
      }
      warnings {
        field
        message
        code
        params
      }
      unavailable
      unavailableReason
    }
  }
`);

export type DraftRuleResult = DraftDetectionRuleFromTextMutation['draftDetectionRuleFromText'];
export type DraftDiagnostic = DraftRuleResult['diagnostics'][number];
export type { MetricHintInput };

// draftDetectionRuleFromText asks the tenant's default model to draft a rule from `text`,
// passing the profile's metric vocabulary so the model references real keys. It throws only on a
// transport/auth failure; an unavailable provider, a non-compiling draft, and a compiling draft
// all come back in the result (unavailable / !ok+diagnostics / ok+definition respectively).
export async function draftDetectionRuleFromText(input: {
  text: string;
  profileToken: string;
  metrics: MetricHintInput[];
}): Promise<DraftRuleResult> {
  const data = await gql('event-processing', DRAFT_DETECTION_RULE_FROM_TEXT, { input });
  return data.draftDetectionRuleFromText;
}

// ── Replay preview (ADR-053 slice 9d — the headline) ──────────────────────
// Run the DRAFT rule (the current canvas graph) against replayed history and show the
// RAISE/RESOLVE edges it WOULD have produced over a window — "what would this rule have done?".
// The server builds a throwaway in-memory DETECT core over an ephemeral replay consumer and
// collects edges instead of publishing, so it never perturbs the live engine. Compile failures
// come back as ok:false + diagnostics; an unpublished profile / aged-out window / scan cap comes
// back as a degraded (but non-error) result.

// The trace sub-selection (slice 9e) — what each canvas node did for a firing, for the canvas
// overlay. Requested only when input.trace is set; empty on every firing otherwise.
const PREVIEW_RULE = graphql(`
  query PreviewRule($input: PreviewRuleInput!) {
    previewRule(input: $input) {
      ok
      firings {
        occurredAt
        series
        signal
        trace {
          nodeId
          kind
          disposition
          detail
        }
      }
      stats {
        eventsScanned
        firingCount
        evalErrors
        wallMs
        recalculatedSamples
        calculatedSkips
      }
      degraded
      diagnostics {
        nodeId
        severity
        message
        code
        params
      }
    }
  }
`);

export type PreviewResult = PreviewRuleQuery['previewRule'];
export type PreviewFiring = PreviewResult['firings'][number];
export type NodeTraceStep = PreviewFiring['trace'][number];

// previewRule runs a draft (a canvas graph OR a rules.Rule definition) against history over an
// RFC3339 window. It throws only on transport/auth failure; a compile rejection or a degraded run
// comes back in the result. Exactly one of graph/ruleDefinition should be set. Set trace to attach a
// per-firing node trace (canvas graph only — a ruleDefinition draft has no canvas node map).
// draftMetrics is the profile's DRAFT metric list: when given, every replayed reading has its
// calculated metrics recomputed with the draft's formulas instead of the values stored when it
// was recorded, so the draft rule is previewed against what the draft profile would compute.
export async function previewRule(input: {
  graph?: string;
  ruleDefinition?: string;
  profileToken: string;
  start: string;
  end: string;
  trace?: boolean;
  draftMetrics?: PreviewMetricInput[];
}): Promise<PreviewResult> {
  const data = await gql('event-processing', PREVIEW_RULE, { input });
  return data.previewRule;
}

// ── Rule health (ADR-051 slice 7b/7c) ─────────────────────────────────────
// Per-rule status / last-fired / fire-count for a profile's ACTIVE published version.

export type RuleHealth = RuleHealthQuery['ruleHealth'][number];

const RULE_HEALTH = graphql(`
  query RuleHealth($profileToken: String!) {
    ruleHealth(profileToken: $profileToken) {
      ruleId
      ruleToken
      name
      status
      lastFiredAt
      fireCount
      lastSignal
      message
      historyRemovedAt
    }
  }
`);

export async function listRuleHealth(profileToken: string): Promise<RuleHealth[]> {
  const data = await gql('event-processing', RULE_HEALTH, { profileToken });
  return data.ruleHealth;
}

const LIVE_AVERAGE_USAGE = graphql(`
  query LiveAverageUsage {
    liveAverageUsage {
      readings
      readingsAllowed
      windows
      windowsAllowed
      overLimit
      noRoom
    }
  }
`);

/** What this tenant's averages over time hold; null while they are off or the service is older. */
export async function liveAverageUsage(): Promise<LiveAverageUsageQuery['liveAverageUsage']> {
  try {
    return (await gql('event-processing', LIVE_AVERAGE_USAGE)).liveAverageUsage;
  } catch (err) {
    if (refusedAsUnserved(err, [unservedField('Query', 'liveAverageUsage')])) return null;
    throw err;
  }
}

// ── Gate crossings (Preview) ──────────────────────────────────────────────
// The recorded passages through a gate, newest first.
const GATE_CROSSINGS = graphql(`
  query GateCrossings($gateToken: String!, $startTime: String!, $endTime: String!, $pageSize: Int, $after: String) {
    gateCrossings(gateToken: $gateToken, startTime: $startTime, endTime: $endTime, pageSize: $pageSize, after: $after) {
      crossings {
        deviceToken
        crossedAt
        direction
        speed
      }
      hasMore
      endCursor
    }
  }
`);

export type GateCrossing = GateCrossingsQuery['gateCrossings']['crossings'][number];

export async function listGateCrossings(input: {
  gateToken: string;
  startTime: string;
  endTime: string;
  after: string | null;
}): Promise<GateCrossingsQuery['gateCrossings']> {
  return (await servedAfterUpgrade(unservedField('Query', 'gateCrossings'), () =>
    gql('event-processing', GATE_CROSSINGS, { ...input, pageSize: 100 }))).gateCrossings;
}

// ── Live detection feed (ADR-037 / ADR-057 slice 7c) ──────────────────────
// The stream of a profile's DETECT firings (raised/resolved), consumed by
// useDetectionStream. Best-effort delivery: it is a live feed, not a source of
// truth (ruleHealth's fire counts are the durable record) — a consumer treats
// each event as an append to a capped recent-firings list and re-runs ruleHealth
// on reconnect. Exported (unlike the query documents) because the hook passes it
// to the SDK subscribe().
export type DetectionStreamData = DetectionStreamSubscription;
export type DetectionEvent = DetectionStreamSubscription['detectionStream'];

export const DETECTION_STREAM = graphql(`
  subscription DetectionStream($profileToken: String!) {
    detectionStream(profileToken: $profileToken) {
      ruleId
      ruleToken
      kind
      edge
      series
      occurredTime
      severity
      value
    }
  }
`);
