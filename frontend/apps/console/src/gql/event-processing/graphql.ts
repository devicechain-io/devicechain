/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** A metric of the profile a rule belongs to, as the validation gate needs it. */
export type DetectionMetricInput = {
  /** The metric's data type: DOUBLE, INT, BOOLEAN or STRING. */
  dataType: string;
  /** The metric key, as a measurement names it. */
  key: string;
};

/** One detection rule submitted for validation. */
export type DetectionRuleInput = {
  /** The rule definition, as a JSON document serialized to a string. */
  definition: string;
  /**
   * Whether the rule is scoped to a device group. Some rule kinds (absence and correlation)
   * cannot be group-scoped and are rejected if this is true. Defaults to false.
   */
  groupScoped?: boolean | null | undefined;
  /** The rule's token, used to name the rule in errors and warnings. */
  token: string;
};

/** Input to draftDetectionRuleFromText. */
export type DraftRuleFromTextInput = {
  /**
   * Optional metric vocabulary of the target profile, so the model refers to real metric keys.
   * Omit it and the model works from the description alone.
   */
  metrics?: Array<MetricHintInput> | null | undefined;
  /** Token of the target device profile. */
  profileToken: string;
  /** The author's plain-language description of the rule they want. */
  text: string;
};

/** Preview. Which way a device passed a gate. */
export type GateDirection =
  /** Along the gate's heading. */
  | 'FORWARD'
  /** Against the gate's heading. */
  | 'REVERSE';

/**
 * One metric of the target profile's vocabulary, offered to the model as context. Only key is
 * required.
 */
export type MetricHintInput = {
  /** The metric's data type, as a hint. */
  dataType?: string | null | undefined;
  /** What the metric measures, as a hint. */
  description?: string | null | undefined;
  /** The metric's key. */
  key: string;
  /** The metric's unit, as a hint. */
  unit?: string | null | undefined;
};

/**
 * One metric definition of a draft device profile, as the preview reads it: a measured metric
 * when expression is omitted, a calculated one when it is given.
 */
export type PreviewMetricInput = {
  /** The metric's data type: DOUBLE, INT, BOOLEAN or STRING. */
  dataType: string;
  /** The formula of a calculated metric. Omit for a measured metric. */
  expression?: string | null | undefined;
  /** Largest value a calculated metric may take; a result above it produces no value. */
  maxValue?: number | null | undefined;
  /** The metric's key, as readings and formulas name it. */
  metricKey: string;
  /** Smallest value a calculated metric may take; a result below it produces no value. */
  minValue?: number | null | undefined;
};

/** Input to previewRule. Exactly one of graph and ruleDefinition names the draft. */
export type PreviewRuleInput = {
  /**
   * The draft profile's metric definitions, measured and calculated. When given, every replayed
   * reading has its calculated metrics recomputed from its stored measured values with these
   * formulas, replacing the values stored when it was recorded, so the draft rule is previewed
   * against the values the draft profile would compute once published; a calculated metric the
   * list does not declare has no value. Omit to preview the values as stored. The formulas are
   * checked as a publish checks them, and a problem is returned in diagnostics. A formula that
   * reads a number its device carries (`device.name`) is recomputed with that device's CURRENT
   * metadata, read now, so a reading stored under an older value previews under today's; a
   * device without it, or that cannot be read, has no value for those readings, and the result
   * says so. At most 1000 entries. Nothing computed here is stored or streamed.
   */
  draftMetrics?: Array<PreviewMetricInput> | null | undefined;
  /**
   * End of the replay window by event occurred time, as an RFC 3339 timestamp. Must be after
   * start. A window longer than 24 hours is shortened to the 24 hours ending at end, and the
   * result says so in degraded.
   */
  end: string;
  /** A canvas definition, as the JSON document the console editor emits, serialized to a string. */
  graph?: string | null | undefined;
  /** Token of the device profile whose published history the draft is replayed against. */
  profileToken: string;
  /** A rule definition, as a JSON document serialized to a string (the form builder's output). */
  ruleDefinition?: string | null | undefined;
  /** Start of the replay window by event occurred time, as an RFC 3339 timestamp. */
  start: string;
  /**
   * When true and the draft is a canvas graph, each firing carries a per-node trace of what
   * every canvas node did for it. Off by default; ignored for a ruleDefinition draft.
   */
  trace?: boolean | null | undefined;
};

/** The status of a live detection rule. */
export type RuleStatus =
  /** The rule compiles under the current limits and is running. */
  | 'ACTIVE'
  /**
   * The published rule no longer compiles under the current limits (for example after a maximum
   * rule duration was lowered). It is surfaced so its author can re-author it. A rule that
   * failed to compile at publish time never reaches this state, because publishing is refused.
   */
  | 'COMPILE_ERROR';

/** (Preview: may change in a minor release.) What an alarm must do in one test. */
export type SolutionCheckExpectation =
  /** (Preview: may change in a minor release.) A reading back inside the limit clears the alarm. */
  | 'CLEARS'
  /** (Preview: may change in a minor release.) A reading past the limit raises the alarm once. */
  | 'RAISES'
  /** (Preview: may change in a minor release.) A reading inside the limit raises nothing. */
  | 'STAYS_QUIET'
  /** (Preview: may change in a minor release.) One second before the required time has passed, nothing is raised. */
  | 'WAITS';

/** (Preview: may change in a minor release.) The outcome of a solution draft. */
export type SolutionDraftStatus =
  /** (Preview: may change in a minor release.) The AI service is busy or could not answer. Try again later. */
  | 'BUSY'
  /** (Preview: may change in a minor release.) The model's answer was longer than allowed and was cut off. Ask for fewer readings or alarms. */
  | 'CUT_OFF'
  /** (Preview: may change in a minor release.) The recipe is ready to review. */
  | 'DRAFTED'
  /** (Preview: may change in a minor release.) The AI service is not set up correctly, for example its key is missing or was refused. An operator must correct it. */
  | 'MISCONFIGURED'
  /** (Preview: may change in a minor release.) The description lacks something, such as an alarm limit. Add it and try again. */
  | 'NEEDS_DETAIL'
  /** (Preview: may change in a minor release.) The tenant is over its AI request limit. Wait a moment and try again. */
  | 'RATE_LIMITED'
  /** (Preview: may change in a minor release.) The model declined the description. */
  | 'REFUSED'
  /** (Preview: may change in a minor release.) No acceptable recipe came back within the allowed attempts, or the description is empty or too long. */
  | 'REJECTED'
  /** (Preview: may change in a minor release.) The model did not answer in time. */
  | 'TIMED_OUT'
  /** (Preview: may change in a minor release.) AI is not set up on this installation, the tenant has not opted in to it, or no model is assigned to the tenant. */
  | 'UNAVAILABLE';

export type ValidateDetectionRulesQueryVariables = Exact<{
  rules: Array<DetectionRuleInput> | DetectionRuleInput;
}>;


export type ValidateDetectionRulesQuery = { validateDetectionRules: { valid: boolean, errors: Array<{ index: number, token: string, message: string }>, warnings: Array<{ code: string, params: Array<string>, message: string }> } };

export type ValidateDetectionRulesWithMetricsQueryVariables = Exact<{
  rules: Array<DetectionRuleInput> | DetectionRuleInput;
  metrics?: Array<DetectionMetricInput> | DetectionMetricInput | null | undefined;
}>;


export type ValidateDetectionRulesWithMetricsQuery = { validateDetectionRules: { valid: boolean, errors: Array<{ index: number, token: string, message: string }>, warnings: Array<{ code: string, params: Array<string>, message: string }> } };

export type CompileCanvasQueryVariables = Exact<{
  graph: string;
  profileToken: string;
}>;


export type CompileCanvasQuery = { compileCanvas: { ok: boolean, definition: string | null, estimatedCost: number | null, diagnostics: Array<{ nodeId: string | null, severity: string, message: string, code: string | null, params: Array<string> }> } };

export type DraftDetectionRuleFromTextMutationVariables = Exact<{
  input: DraftRuleFromTextInput;
}>;


export type DraftDetectionRuleFromTextMutation = { draftDetectionRuleFromText: { ok: boolean, definition: string | null, estimatedCost: number | null, model: string | null, provider: string | null, attempts: number, rawCandidate: string | null, unavailable: boolean, unavailableReason: string | null, diagnostics: Array<{ field: string | null, message: string }>, warnings: Array<{ field: string | null, message: string, code: string | null, params: Array<string> }> } };

export type PreviewRuleQueryVariables = Exact<{
  input: PreviewRuleInput;
}>;


export type PreviewRuleQuery = { previewRule: { ok: boolean, degraded: string | null, firings: Array<{ occurredAt: string, series: string, signal: string, trace: Array<{ nodeId: string, kind: string, disposition: string, detail: string | null }> }>, stats: { eventsScanned: number, firingCount: number, evalErrors: number, wallMs: number, recalculatedSamples: number, calculatedSkips: number }, diagnostics: Array<{ nodeId: string | null, severity: string, message: string, code: string | null, params: Array<string> }> } };

export type RuleHealthQueryVariables = Exact<{
  profileToken: string;
}>;


export type RuleHealthQuery = { ruleHealth: Array<{ ruleId: string, ruleToken: string, name: string, status: RuleStatus, lastFiredAt: string | null, fireCount: number, lastSignal: string | null, message: string | null, historyRemovedAt: string | null }> };

export type LiveAverageUsageQueryVariables = Exact<{ [key: string]: never; }>;


export type LiveAverageUsageQuery = { liveAverageUsage: { readings: number, readingsAllowed: number, windows: number, windowsAllowed: number, overLimit: number, noRoom: number } | null };

export type GateCrossingsQueryVariables = Exact<{
  gateToken: string;
  startTime: string;
  endTime: string;
  pageSize?: number | null | undefined;
  after?: string | null | undefined;
}>;


export type GateCrossingsQuery = { gateCrossings: { hasMore: boolean, endCursor: string | null, crossings: Array<{ deviceToken: string, crossedAt: string, direction: GateDirection, speed: number }> } };

export type DetectionStreamSubscriptionVariables = Exact<{
  profileToken: string;
}>;


export type DetectionStreamSubscription = { detectionStream: { ruleId: string, ruleToken: string, kind: string, edge: string, series: string, occurredTime: string, severity: string | null, value: number | null } };

export type CompileSolutionQueryVariables = Exact<{
  recipeJson: string;
}>;


export type CompileSolutionQuery = { compileSolution: { deviceBundleJson: string | null, checks: Array<{ alarmKey: string, expect: SolutionCheckExpectation, value: number, seconds: number, passed: boolean }>, diagnostics: Array<{ path: string, code: string }> } };

export type DraftSolutionFromTextMutationVariables = Exact<{
  text: string;
}>;


export type DraftSolutionFromTextMutation = { draftSolutionFromText: { status: SolutionDraftStatus, recipeJson: string | null, question: string | null, diagnostics: Array<{ path: string, code: string }> } };

export class TypedDocumentString<TResult, TVariables>
  extends String
  implements DocumentTypeDecoration<TResult, TVariables>
{
  __apiType?: NonNullable<DocumentTypeDecoration<TResult, TVariables>['__apiType']>;
  private value: string;
  public __meta__?: Record<string, any> | undefined;

  constructor(value: string, __meta__?: Record<string, any> | undefined) {
    super(value);
    this.value = value;
    this.__meta__ = __meta__;
  }

  override toString(): string & DocumentTypeDecoration<TResult, TVariables> {
    return this.value;
  }
}

export const ValidateDetectionRulesDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<ValidateDetectionRulesQuery, ValidateDetectionRulesQueryVariables>;
export const ValidateDetectionRulesWithMetricsDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<ValidateDetectionRulesWithMetricsQuery, ValidateDetectionRulesWithMetricsQueryVariables>;
export const CompileCanvasDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<CompileCanvasQuery, CompileCanvasQueryVariables>;
export const DraftDetectionRuleFromTextDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<DraftDetectionRuleFromTextMutation, DraftDetectionRuleFromTextMutationVariables>;
export const PreviewRuleDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<PreviewRuleQuery, PreviewRuleQueryVariables>;
export const RuleHealthDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<RuleHealthQuery, RuleHealthQueryVariables>;
export const LiveAverageUsageDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<LiveAverageUsageQuery, LiveAverageUsageQueryVariables>;
export const GateCrossingsDocument = new TypedDocumentString(`
    query GateCrossings($gateToken: String!, $startTime: String!, $endTime: String!, $pageSize: Int, $after: String) {
  gateCrossings(
    gateToken: $gateToken
    startTime: $startTime
    endTime: $endTime
    pageSize: $pageSize
    after: $after
  ) {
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
    `) as unknown as TypedDocumentString<GateCrossingsQuery, GateCrossingsQueryVariables>;
export const DetectionStreamDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<DetectionStreamSubscription, DetectionStreamSubscriptionVariables>;
export const CompileSolutionDocument = new TypedDocumentString(`
    query CompileSolution($recipeJson: String!) {
  compileSolution(recipeJson: $recipeJson) {
    deviceBundleJson
    checks {
      alarmKey
      expect
      value
      seconds
      passed
    }
    diagnostics {
      path
      code
    }
  }
}
    `) as unknown as TypedDocumentString<CompileSolutionQuery, CompileSolutionQueryVariables>;
export const DraftSolutionFromTextDocument = new TypedDocumentString(`
    mutation DraftSolutionFromText($text: String!) {
  draftSolutionFromText(text: $text) {
    status
    recipeJson
    question
    diagnostics {
      path
      code
    }
  }
}
    `) as unknown as TypedDocumentString<DraftSolutionFromTextMutation, DraftSolutionFromTextMutationVariables>;