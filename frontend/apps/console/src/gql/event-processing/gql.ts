/* eslint-disable */
import * as types from './graphql';



/**
 * Map of all GraphQL operations in the project.
 *
 * This map has several performance disadvantages:
 * 1. It is not tree-shakeable, so it will include all operations in the project.
 * 2. It is not minifiable, so the string of a GraphQL query will be multiple times inside the bundle.
 * 3. It does not support dead code elimination, so it will add unused operations.
 *
 * Therefore it is highly recommended to use the babel or swc plugin for production.
 * Learn more about it here: https://the-guild.dev/graphql/codegen/plugins/presets/preset-client#reducing-bundle-size
 */
type Documents = {
    "\n  query ValidateDetectionRules($rules: [DetectionRuleInput!]!) {\n    validateDetectionRules(rules: $rules) {\n      valid\n      errors {\n        index\n        token\n        message\n      }\n      warnings {\n        code\n        params\n        message\n      }\n    }\n  }\n": typeof types.ValidateDetectionRulesDocument,
    "\n  query ValidateDetectionRulesWithMetrics($rules: [DetectionRuleInput!]!, $metrics: [DetectionMetricInput!]) {\n    validateDetectionRules(rules: $rules, metrics: $metrics) {\n      valid\n      errors {\n        index\n        token\n        message\n      }\n      warnings {\n        code\n        params\n        message\n      }\n    }\n  }\n": typeof types.ValidateDetectionRulesWithMetricsDocument,
    "\n  query CompileCanvas($graph: String!, $profileToken: String!) {\n    compileCanvas(graph: $graph, profileToken: $profileToken) {\n      ok\n      definition\n      estimatedCost\n      diagnostics {\n        nodeId\n        severity\n        message\n        code\n        params\n      }\n    }\n  }\n": typeof types.CompileCanvasDocument,
    "\n  mutation DraftDetectionRuleFromText($input: DraftRuleFromTextInput!) {\n    draftDetectionRuleFromText(input: $input) {\n      ok\n      definition\n      estimatedCost\n      model\n      provider\n      attempts\n      rawCandidate\n      diagnostics {\n        field\n        message\n      }\n      warnings {\n        field\n        message\n        code\n        params\n      }\n      unavailable\n      unavailableReason\n    }\n  }\n": typeof types.DraftDetectionRuleFromTextDocument,
    "\n  query PreviewRule($input: PreviewRuleInput!) {\n    previewRule(input: $input) {\n      ok\n      firings {\n        occurredAt\n        series\n        signal\n        trace {\n          nodeId\n          kind\n          disposition\n          detail\n        }\n      }\n      stats {\n        eventsScanned\n        firingCount\n        evalErrors\n        wallMs\n        recalculatedSamples\n        calculatedSkips\n      }\n      degraded\n      diagnostics {\n        nodeId\n        severity\n        message\n        code\n        params\n      }\n    }\n  }\n": typeof types.PreviewRuleDocument,
    "\n  query RuleHealth($profileToken: String!) {\n    ruleHealth(profileToken: $profileToken) {\n      ruleId\n      ruleToken\n      name\n      status\n      lastFiredAt\n      fireCount\n      lastSignal\n      message\n      historyRemovedAt\n    }\n  }\n": typeof types.RuleHealthDocument,
    "\n  query LiveAverageUsage {\n    liveAverageUsage {\n      readings\n      readingsAllowed\n      windows\n      windowsAllowed\n      overLimit\n      noRoom\n    }\n  }\n": typeof types.LiveAverageUsageDocument,
    "\n  query GateCrossings($gateToken: String!, $startTime: String!, $endTime: String!, $pageSize: Int, $after: String) {\n    gateCrossings(gateToken: $gateToken, startTime: $startTime, endTime: $endTime, pageSize: $pageSize, after: $after) {\n      crossings {\n        deviceToken\n        crossedAt\n        direction\n        speed\n      }\n      hasMore\n      endCursor\n    }\n  }\n": typeof types.GateCrossingsDocument,
    "\n  subscription DetectionStream($profileToken: String!) {\n    detectionStream(profileToken: $profileToken) {\n      ruleId\n      ruleToken\n      kind\n      edge\n      series\n      occurredTime\n      severity\n      value\n    }\n  }\n": typeof types.DetectionStreamDocument,
    "\n  query CompileSolution($recipeJson: String!) {\n    compileSolution(recipeJson: $recipeJson) {\n      deviceBundleJson\n      checks {\n        alarmKey\n        expect\n        value\n        seconds\n        passed\n      }\n      diagnostics {\n        path\n        code\n      }\n    }\n  }\n": typeof types.CompileSolutionDocument,
    "\n  mutation DraftSolutionFromText($text: String!) {\n    draftSolutionFromText(text: $text) {\n      status\n      recipeJson\n      question\n      diagnostics {\n        path\n        code\n      }\n    }\n  }\n": typeof types.DraftSolutionFromTextDocument,
};
const documents: Documents = {
    "\n  query ValidateDetectionRules($rules: [DetectionRuleInput!]!) {\n    validateDetectionRules(rules: $rules) {\n      valid\n      errors {\n        index\n        token\n        message\n      }\n      warnings {\n        code\n        params\n        message\n      }\n    }\n  }\n": types.ValidateDetectionRulesDocument,
    "\n  query ValidateDetectionRulesWithMetrics($rules: [DetectionRuleInput!]!, $metrics: [DetectionMetricInput!]) {\n    validateDetectionRules(rules: $rules, metrics: $metrics) {\n      valid\n      errors {\n        index\n        token\n        message\n      }\n      warnings {\n        code\n        params\n        message\n      }\n    }\n  }\n": types.ValidateDetectionRulesWithMetricsDocument,
    "\n  query CompileCanvas($graph: String!, $profileToken: String!) {\n    compileCanvas(graph: $graph, profileToken: $profileToken) {\n      ok\n      definition\n      estimatedCost\n      diagnostics {\n        nodeId\n        severity\n        message\n        code\n        params\n      }\n    }\n  }\n": types.CompileCanvasDocument,
    "\n  mutation DraftDetectionRuleFromText($input: DraftRuleFromTextInput!) {\n    draftDetectionRuleFromText(input: $input) {\n      ok\n      definition\n      estimatedCost\n      model\n      provider\n      attempts\n      rawCandidate\n      diagnostics {\n        field\n        message\n      }\n      warnings {\n        field\n        message\n        code\n        params\n      }\n      unavailable\n      unavailableReason\n    }\n  }\n": types.DraftDetectionRuleFromTextDocument,
    "\n  query PreviewRule($input: PreviewRuleInput!) {\n    previewRule(input: $input) {\n      ok\n      firings {\n        occurredAt\n        series\n        signal\n        trace {\n          nodeId\n          kind\n          disposition\n          detail\n        }\n      }\n      stats {\n        eventsScanned\n        firingCount\n        evalErrors\n        wallMs\n        recalculatedSamples\n        calculatedSkips\n      }\n      degraded\n      diagnostics {\n        nodeId\n        severity\n        message\n        code\n        params\n      }\n    }\n  }\n": types.PreviewRuleDocument,
    "\n  query RuleHealth($profileToken: String!) {\n    ruleHealth(profileToken: $profileToken) {\n      ruleId\n      ruleToken\n      name\n      status\n      lastFiredAt\n      fireCount\n      lastSignal\n      message\n      historyRemovedAt\n    }\n  }\n": types.RuleHealthDocument,
    "\n  query LiveAverageUsage {\n    liveAverageUsage {\n      readings\n      readingsAllowed\n      windows\n      windowsAllowed\n      overLimit\n      noRoom\n    }\n  }\n": types.LiveAverageUsageDocument,
    "\n  query GateCrossings($gateToken: String!, $startTime: String!, $endTime: String!, $pageSize: Int, $after: String) {\n    gateCrossings(gateToken: $gateToken, startTime: $startTime, endTime: $endTime, pageSize: $pageSize, after: $after) {\n      crossings {\n        deviceToken\n        crossedAt\n        direction\n        speed\n      }\n      hasMore\n      endCursor\n    }\n  }\n": types.GateCrossingsDocument,
    "\n  subscription DetectionStream($profileToken: String!) {\n    detectionStream(profileToken: $profileToken) {\n      ruleId\n      ruleToken\n      kind\n      edge\n      series\n      occurredTime\n      severity\n      value\n    }\n  }\n": types.DetectionStreamDocument,
    "\n  query CompileSolution($recipeJson: String!) {\n    compileSolution(recipeJson: $recipeJson) {\n      deviceBundleJson\n      checks {\n        alarmKey\n        expect\n        value\n        seconds\n        passed\n      }\n      diagnostics {\n        path\n        code\n      }\n    }\n  }\n": types.CompileSolutionDocument,
    "\n  mutation DraftSolutionFromText($text: String!) {\n    draftSolutionFromText(text: $text) {\n      status\n      recipeJson\n      question\n      diagnostics {\n        path\n        code\n      }\n    }\n  }\n": types.DraftSolutionFromTextDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ValidateDetectionRules($rules: [DetectionRuleInput!]!) {\n    validateDetectionRules(rules: $rules) {\n      valid\n      errors {\n        index\n        token\n        message\n      }\n      warnings {\n        code\n        params\n        message\n      }\n    }\n  }\n"): typeof import('./graphql').ValidateDetectionRulesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ValidateDetectionRulesWithMetrics($rules: [DetectionRuleInput!]!, $metrics: [DetectionMetricInput!]) {\n    validateDetectionRules(rules: $rules, metrics: $metrics) {\n      valid\n      errors {\n        index\n        token\n        message\n      }\n      warnings {\n        code\n        params\n        message\n      }\n    }\n  }\n"): typeof import('./graphql').ValidateDetectionRulesWithMetricsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CompileCanvas($graph: String!, $profileToken: String!) {\n    compileCanvas(graph: $graph, profileToken: $profileToken) {\n      ok\n      definition\n      estimatedCost\n      diagnostics {\n        nodeId\n        severity\n        message\n        code\n        params\n      }\n    }\n  }\n"): typeof import('./graphql').CompileCanvasDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DraftDetectionRuleFromText($input: DraftRuleFromTextInput!) {\n    draftDetectionRuleFromText(input: $input) {\n      ok\n      definition\n      estimatedCost\n      model\n      provider\n      attempts\n      rawCandidate\n      diagnostics {\n        field\n        message\n      }\n      warnings {\n        field\n        message\n        code\n        params\n      }\n      unavailable\n      unavailableReason\n    }\n  }\n"): typeof import('./graphql').DraftDetectionRuleFromTextDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PreviewRule($input: PreviewRuleInput!) {\n    previewRule(input: $input) {\n      ok\n      firings {\n        occurredAt\n        series\n        signal\n        trace {\n          nodeId\n          kind\n          disposition\n          detail\n        }\n      }\n      stats {\n        eventsScanned\n        firingCount\n        evalErrors\n        wallMs\n        recalculatedSamples\n        calculatedSkips\n      }\n      degraded\n      diagnostics {\n        nodeId\n        severity\n        message\n        code\n        params\n      }\n    }\n  }\n"): typeof import('./graphql').PreviewRuleDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query RuleHealth($profileToken: String!) {\n    ruleHealth(profileToken: $profileToken) {\n      ruleId\n      ruleToken\n      name\n      status\n      lastFiredAt\n      fireCount\n      lastSignal\n      message\n      historyRemovedAt\n    }\n  }\n"): typeof import('./graphql').RuleHealthDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query LiveAverageUsage {\n    liveAverageUsage {\n      readings\n      readingsAllowed\n      windows\n      windowsAllowed\n      overLimit\n      noRoom\n    }\n  }\n"): typeof import('./graphql').LiveAverageUsageDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GateCrossings($gateToken: String!, $startTime: String!, $endTime: String!, $pageSize: Int, $after: String) {\n    gateCrossings(gateToken: $gateToken, startTime: $startTime, endTime: $endTime, pageSize: $pageSize, after: $after) {\n      crossings {\n        deviceToken\n        crossedAt\n        direction\n        speed\n      }\n      hasMore\n      endCursor\n    }\n  }\n"): typeof import('./graphql').GateCrossingsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  subscription DetectionStream($profileToken: String!) {\n    detectionStream(profileToken: $profileToken) {\n      ruleId\n      ruleToken\n      kind\n      edge\n      series\n      occurredTime\n      severity\n      value\n    }\n  }\n"): typeof import('./graphql').DetectionStreamDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CompileSolution($recipeJson: String!) {\n    compileSolution(recipeJson: $recipeJson) {\n      deviceBundleJson\n      checks {\n        alarmKey\n        expect\n        value\n        seconds\n        passed\n      }\n      diagnostics {\n        path\n        code\n      }\n    }\n  }\n"): typeof import('./graphql').CompileSolutionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DraftSolutionFromText($text: String!) {\n    draftSolutionFromText(text: $text) {\n      status\n      recipeJson\n      question\n      diagnostics {\n        path\n        code\n      }\n    }\n  }\n"): typeof import('./graphql').DraftSolutionFromTextDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
