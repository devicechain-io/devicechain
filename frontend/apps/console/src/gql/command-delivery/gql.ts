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
    "\n  query Commands($criteria: CommandSearchCriteria!) {\n    commands(criteria: $criteria) {\n      results {\n        id\n        token\n        deviceToken\n        batchToken\n        name\n        payload\n        status\n        queuedTime\n        sentTime\n        respondedTime\n        expiresAt\n        dispatchAfter\n        maintenanceWindowToken\n        responsePayload\n        error\n        outcome\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.CommandsDocument,
    "\n  query CommandByToken($tokens: [String!]!) {\n    commandsByToken(tokens: $tokens) {\n      ...LinkedCommand\n    }\n  }\n": typeof types.CommandByTokenDocument,
    "\n  query CommandById($ids: [String!]!) {\n    commandsById(ids: $ids) {\n      ...LinkedCommand\n    }\n  }\n": typeof types.CommandByIdDocument,
    "\n  fragment LinkedCommand on Command {\n    id\n    token\n    deviceToken\n    batchToken\n    name\n    payload\n    status\n    queuedTime\n    sentTime\n    respondedTime\n    expiresAt\n    dispatchAfter\n    maintenanceWindowToken\n    responsePayload\n    error\n    outcome\n  }\n": typeof types.LinkedCommandFragmentDoc,
    "\n  query CommandReissueDetails($ids: [String!]!, $checkEligibility: Boolean!) {\n    commandsById(ids: $ids) {\n      canReissue @include(if: $checkEligibility)\n      reissuedFromId\n    }\n  }\n": typeof types.CommandReissueDetailsDocument,
    "\n  mutation ReissueCommand($of: ID!, $token: String!, $includeUnknown: Boolean) {\n    reissueCommand(of: $of, token: $token, includeUnknown: $includeUnknown) {\n      command { token }\n      rejection { code reason }\n    }\n  }\n": typeof types.ReissueCommandDocument,
    "\n  mutation CreateCommand($request: CommandCreateRequest!) {\n    createCommand(request: $request) {\n      command {\n        id\n        token\n        status\n      }\n      rejection {\n        code\n        reason\n      }\n    }\n  }\n": typeof types.CreateCommandDocument,
    "\n  query CommandBatches($criteria: CommandBatchSearchCriteria!) {\n    commandBatches(criteria: $criteria) {\n      results {\n        id\n        token\n        createdAt\n        name\n        targetKind\n        groupToken\n        groupVersion\n        allowPartial\n        resolved\n        accepted\n        waiting\n        cancelledAt\n        cancelledCount\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.CommandBatchesDocument,
    "\n  query CommandBatchesByToken($tokens: [String!]!) {\n    commandBatchesByToken(tokens: $tokens) {\n      id\n      token\n      createdAt\n      name\n      payload\n      targetKind\n      groupToken\n      groupVersion\n      allowPartial\n      resolved\n      accepted\n      waiting\n      refusals {\n        deviceToken\n        code\n        reason\n      }\n      refusalCounts {\n        code\n        count\n      }\n      cancelledAt\n      cancelledCount\n      retryOf\n      retries\n    }\n  }\n": typeof types.CommandBatchesByTokenDocument,
    "\n  mutation CreateCommandBatch($request: CommandBatchCreateRequest!) {\n    createCommandBatch(request: $request) {\n      batch {\n        id\n        token\n        name\n        targetKind\n        resolved\n        accepted\n      }\n      rejection {\n        code\n        reason\n        resolved\n        refusals {\n          deviceToken\n          code\n          reason\n        }\n        refusalCounts {\n          code\n          count\n        }\n      }\n    }\n  }\n": typeof types.CreateCommandBatchDocument,
    "\n  mutation RetryCommandBatch($request: CommandBatchRetryRequest!) {\n    retryCommandBatch(request: $request) {\n      batch {\n        id\n        token\n        retryOf\n        resolved\n        accepted\n      }\n      rejection {\n        code\n        reason\n        resolved\n        refusals {\n          deviceToken\n          code\n          reason\n        }\n      }\n    }\n  }\n": typeof types.RetryCommandBatchDocument,
    "\n  mutation CancelCommand($token: String!) {\n    cancelCommand(token: $token) {\n      id\n      token\n      status\n    }\n  }\n": typeof types.CancelCommandDocument,
    "\n  mutation CancelCommandBatch($token: String!) {\n    cancelCommandBatch(token: $token) {\n      cancelled\n      alreadySent\n      alreadyFinished\n      matched\n    }\n  }\n": typeof types.CancelCommandBatchDocument,
    "\n  query DeviceCommandHold($deviceToken: String!) {\n    deviceCommandHold(deviceToken: $deviceToken) {\n      disabled\n      heldCount\n    }\n  }\n": typeof types.DeviceCommandHoldDocument,
    "\n  mutation CancelDeviceCommands($deviceToken: String!) {\n    cancelDeviceCommands(deviceToken: $deviceToken) {\n      cancelled\n    }\n  }\n": typeof types.CancelDeviceCommandsDocument,
    "\n  query CommandAgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note deviceToken command commandCutoff resultRef }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": typeof types.CommandAgentProposalsDocument,
    "\n  query CommandAgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note deviceToken command commandCutoff resultRef }\n  }\n": typeof types.CommandAgentProposalDetailDocument,
    "\n  mutation ApproveCommandAgentProposal($token: String!, $digest: String!) {\n    approveAgentProposal(token: $token, digest: $digest) { token state reasons }\n  }\n": typeof types.ApproveCommandAgentProposalDocument,
    "\n  mutation RejectCommandAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n": typeof types.RejectCommandAgentProposalDocument,
};
const documents: Documents = {
    "\n  query Commands($criteria: CommandSearchCriteria!) {\n    commands(criteria: $criteria) {\n      results {\n        id\n        token\n        deviceToken\n        batchToken\n        name\n        payload\n        status\n        queuedTime\n        sentTime\n        respondedTime\n        expiresAt\n        dispatchAfter\n        maintenanceWindowToken\n        responsePayload\n        error\n        outcome\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.CommandsDocument,
    "\n  query CommandByToken($tokens: [String!]!) {\n    commandsByToken(tokens: $tokens) {\n      ...LinkedCommand\n    }\n  }\n": types.CommandByTokenDocument,
    "\n  query CommandById($ids: [String!]!) {\n    commandsById(ids: $ids) {\n      ...LinkedCommand\n    }\n  }\n": types.CommandByIdDocument,
    "\n  fragment LinkedCommand on Command {\n    id\n    token\n    deviceToken\n    batchToken\n    name\n    payload\n    status\n    queuedTime\n    sentTime\n    respondedTime\n    expiresAt\n    dispatchAfter\n    maintenanceWindowToken\n    responsePayload\n    error\n    outcome\n  }\n": types.LinkedCommandFragmentDoc,
    "\n  query CommandReissueDetails($ids: [String!]!, $checkEligibility: Boolean!) {\n    commandsById(ids: $ids) {\n      canReissue @include(if: $checkEligibility)\n      reissuedFromId\n    }\n  }\n": types.CommandReissueDetailsDocument,
    "\n  mutation ReissueCommand($of: ID!, $token: String!, $includeUnknown: Boolean) {\n    reissueCommand(of: $of, token: $token, includeUnknown: $includeUnknown) {\n      command { token }\n      rejection { code reason }\n    }\n  }\n": types.ReissueCommandDocument,
    "\n  mutation CreateCommand($request: CommandCreateRequest!) {\n    createCommand(request: $request) {\n      command {\n        id\n        token\n        status\n      }\n      rejection {\n        code\n        reason\n      }\n    }\n  }\n": types.CreateCommandDocument,
    "\n  query CommandBatches($criteria: CommandBatchSearchCriteria!) {\n    commandBatches(criteria: $criteria) {\n      results {\n        id\n        token\n        createdAt\n        name\n        targetKind\n        groupToken\n        groupVersion\n        allowPartial\n        resolved\n        accepted\n        waiting\n        cancelledAt\n        cancelledCount\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.CommandBatchesDocument,
    "\n  query CommandBatchesByToken($tokens: [String!]!) {\n    commandBatchesByToken(tokens: $tokens) {\n      id\n      token\n      createdAt\n      name\n      payload\n      targetKind\n      groupToken\n      groupVersion\n      allowPartial\n      resolved\n      accepted\n      waiting\n      refusals {\n        deviceToken\n        code\n        reason\n      }\n      refusalCounts {\n        code\n        count\n      }\n      cancelledAt\n      cancelledCount\n      retryOf\n      retries\n    }\n  }\n": types.CommandBatchesByTokenDocument,
    "\n  mutation CreateCommandBatch($request: CommandBatchCreateRequest!) {\n    createCommandBatch(request: $request) {\n      batch {\n        id\n        token\n        name\n        targetKind\n        resolved\n        accepted\n      }\n      rejection {\n        code\n        reason\n        resolved\n        refusals {\n          deviceToken\n          code\n          reason\n        }\n        refusalCounts {\n          code\n          count\n        }\n      }\n    }\n  }\n": types.CreateCommandBatchDocument,
    "\n  mutation RetryCommandBatch($request: CommandBatchRetryRequest!) {\n    retryCommandBatch(request: $request) {\n      batch {\n        id\n        token\n        retryOf\n        resolved\n        accepted\n      }\n      rejection {\n        code\n        reason\n        resolved\n        refusals {\n          deviceToken\n          code\n          reason\n        }\n      }\n    }\n  }\n": types.RetryCommandBatchDocument,
    "\n  mutation CancelCommand($token: String!) {\n    cancelCommand(token: $token) {\n      id\n      token\n      status\n    }\n  }\n": types.CancelCommandDocument,
    "\n  mutation CancelCommandBatch($token: String!) {\n    cancelCommandBatch(token: $token) {\n      cancelled\n      alreadySent\n      alreadyFinished\n      matched\n    }\n  }\n": types.CancelCommandBatchDocument,
    "\n  query DeviceCommandHold($deviceToken: String!) {\n    deviceCommandHold(deviceToken: $deviceToken) {\n      disabled\n      heldCount\n    }\n  }\n": types.DeviceCommandHoldDocument,
    "\n  mutation CancelDeviceCommands($deviceToken: String!) {\n    cancelDeviceCommands(deviceToken: $deviceToken) {\n      cancelled\n    }\n  }\n": types.CancelDeviceCommandsDocument,
    "\n  query CommandAgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note deviceToken command commandCutoff resultRef }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": types.CommandAgentProposalsDocument,
    "\n  query CommandAgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note deviceToken command commandCutoff resultRef }\n  }\n": types.CommandAgentProposalDetailDocument,
    "\n  mutation ApproveCommandAgentProposal($token: String!, $digest: String!) {\n    approveAgentProposal(token: $token, digest: $digest) { token state reasons }\n  }\n": types.ApproveCommandAgentProposalDocument,
    "\n  mutation RejectCommandAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n": types.RejectCommandAgentProposalDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Commands($criteria: CommandSearchCriteria!) {\n    commands(criteria: $criteria) {\n      results {\n        id\n        token\n        deviceToken\n        batchToken\n        name\n        payload\n        status\n        queuedTime\n        sentTime\n        respondedTime\n        expiresAt\n        dispatchAfter\n        maintenanceWindowToken\n        responsePayload\n        error\n        outcome\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').CommandsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CommandByToken($tokens: [String!]!) {\n    commandsByToken(tokens: $tokens) {\n      ...LinkedCommand\n    }\n  }\n"): typeof import('./graphql').CommandByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CommandById($ids: [String!]!) {\n    commandsById(ids: $ids) {\n      ...LinkedCommand\n    }\n  }\n"): typeof import('./graphql').CommandByIdDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  fragment LinkedCommand on Command {\n    id\n    token\n    deviceToken\n    batchToken\n    name\n    payload\n    status\n    queuedTime\n    sentTime\n    respondedTime\n    expiresAt\n    dispatchAfter\n    maintenanceWindowToken\n    responsePayload\n    error\n    outcome\n  }\n"): typeof import('./graphql').LinkedCommandFragmentDoc;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CommandReissueDetails($ids: [String!]!, $checkEligibility: Boolean!) {\n    commandsById(ids: $ids) {\n      canReissue @include(if: $checkEligibility)\n      reissuedFromId\n    }\n  }\n"): typeof import('./graphql').CommandReissueDetailsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ReissueCommand($of: ID!, $token: String!, $includeUnknown: Boolean) {\n    reissueCommand(of: $of, token: $token, includeUnknown: $includeUnknown) {\n      command { token }\n      rejection { code reason }\n    }\n  }\n"): typeof import('./graphql').ReissueCommandDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateCommand($request: CommandCreateRequest!) {\n    createCommand(request: $request) {\n      command {\n        id\n        token\n        status\n      }\n      rejection {\n        code\n        reason\n      }\n    }\n  }\n"): typeof import('./graphql').CreateCommandDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CommandBatches($criteria: CommandBatchSearchCriteria!) {\n    commandBatches(criteria: $criteria) {\n      results {\n        id\n        token\n        createdAt\n        name\n        targetKind\n        groupToken\n        groupVersion\n        allowPartial\n        resolved\n        accepted\n        waiting\n        cancelledAt\n        cancelledCount\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').CommandBatchesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CommandBatchesByToken($tokens: [String!]!) {\n    commandBatchesByToken(tokens: $tokens) {\n      id\n      token\n      createdAt\n      name\n      payload\n      targetKind\n      groupToken\n      groupVersion\n      allowPartial\n      resolved\n      accepted\n      waiting\n      refusals {\n        deviceToken\n        code\n        reason\n      }\n      refusalCounts {\n        code\n        count\n      }\n      cancelledAt\n      cancelledCount\n      retryOf\n      retries\n    }\n  }\n"): typeof import('./graphql').CommandBatchesByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateCommandBatch($request: CommandBatchCreateRequest!) {\n    createCommandBatch(request: $request) {\n      batch {\n        id\n        token\n        name\n        targetKind\n        resolved\n        accepted\n      }\n      rejection {\n        code\n        reason\n        resolved\n        refusals {\n          deviceToken\n          code\n          reason\n        }\n        refusalCounts {\n          code\n          count\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').CreateCommandBatchDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RetryCommandBatch($request: CommandBatchRetryRequest!) {\n    retryCommandBatch(request: $request) {\n      batch {\n        id\n        token\n        retryOf\n        resolved\n        accepted\n      }\n      rejection {\n        code\n        reason\n        resolved\n        refusals {\n          deviceToken\n          code\n          reason\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').RetryCommandBatchDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CancelCommand($token: String!) {\n    cancelCommand(token: $token) {\n      id\n      token\n      status\n    }\n  }\n"): typeof import('./graphql').CancelCommandDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CancelCommandBatch($token: String!) {\n    cancelCommandBatch(token: $token) {\n      cancelled\n      alreadySent\n      alreadyFinished\n      matched\n    }\n  }\n"): typeof import('./graphql').CancelCommandBatchDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceCommandHold($deviceToken: String!) {\n    deviceCommandHold(deviceToken: $deviceToken) {\n      disabled\n      heldCount\n    }\n  }\n"): typeof import('./graphql').DeviceCommandHoldDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CancelDeviceCommands($deviceToken: String!) {\n    cancelDeviceCommands(deviceToken: $deviceToken) {\n      cancelled\n    }\n  }\n"): typeof import('./graphql').CancelDeviceCommandsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CommandAgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note deviceToken command commandCutoff resultRef }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n"): typeof import('./graphql').CommandAgentProposalsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CommandAgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note deviceToken command commandCutoff resultRef }\n  }\n"): typeof import('./graphql').CommandAgentProposalDetailDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveCommandAgentProposal($token: String!, $digest: String!) {\n    approveAgentProposal(token: $token, digest: $digest) { token state reasons }\n  }\n"): typeof import('./graphql').ApproveCommandAgentProposalDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RejectCommandAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n"): typeof import('./graphql').RejectCommandAgentProposalDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
