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
    "\n  query NotificationPolicies($criteria: NotificationPolicySearchCriteria!) {\n    notificationPolicies(criteria: $criteria) {\n      results {\n        token\n        name\n        enabled\n        rules {\n          severity\n          recipients\n          channel {\n            token\n            enabled\n            channelType\n          }\n        }\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": typeof types.NotificationPoliciesDocument,
    "\n  query NotificationChannels($criteria: NotificationChannelSearchCriteria!) {\n    notificationChannels(criteria: $criteria) {\n      results {\n        token\n        name\n        channelType\n        enabled\n      }\n      pagination { totalRecords }\n    }\n  }\n": typeof types.NotificationChannelsDocument,
    "\n  mutation CreateNotificationPolicy($request: NotificationPolicyCreateRequest!) {\n    createNotificationPolicy(request: $request) {\n      token\n    }\n  }\n": typeof types.CreateNotificationPolicyDocument,
    "\n  query NotificationPolicyRegistry($criteria: NotificationPolicySearchCriteria!) {\n    notificationPolicies(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        enabled\n        notifyOnClear\n        throttleSeconds\n        escalateAfterSeconds\n        maxEscalations\n        metadata\n        quietHoursTimezone\n        quietHoursSlots\n        quietHoursBypassSeverity\n        createdAt\n        updatedAt\n        rules {\n          id\n          severity\n          recipients\n          channel {\n            token\n            name\n          }\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.NotificationPolicyRegistryDocument,
    "\n  query NotificationPolicyByToken($tokens: [String!]!) {\n    notificationPoliciesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      enabled\n      notifyOnClear\n      throttleSeconds\n      escalateAfterSeconds\n      maxEscalations\n      metadata\n      quietHoursTimezone\n      quietHoursSlots\n      quietHoursBypassSeverity\n      createdAt\n      updatedAt\n      rules {\n        id\n        severity\n        recipients\n        channel {\n          token\n          name\n        }\n      }\n    }\n  }\n": typeof types.NotificationPolicyByTokenDocument,
    "\n  mutation CreateNotificationPolicyRecord($request: NotificationPolicyCreateRequest!) {\n    createNotificationPolicy(request: $request) {\n      token\n      updatedAt\n    }\n  }\n": typeof types.CreateNotificationPolicyRecordDocument,
    "\n  mutation UpdateNotificationPolicy(\n    $token: String!\n    $request: NotificationPolicyUpdateRequest!\n    $expectedUpdatedAt: String\n  ) {\n    updateNotificationPolicy(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      token\n      updatedAt\n    }\n  }\n": typeof types.UpdateNotificationPolicyDocument,
    "\n  mutation DeleteNotificationPolicy($token: String!) {\n    deleteNotificationPolicy(token: $token)\n  }\n": typeof types.DeleteNotificationPolicyDocument,
    "\n  query NotificationChannelRegistry($criteria: NotificationChannelSearchCriteria!) {\n    notificationChannels(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        channelType\n        config\n        hasSecret\n        enabled\n        updatedAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.NotificationChannelRegistryDocument,
    "\n  query NotificationChannelTypes {\n    notificationChannelTypes {\n      id\n      label\n      description\n      available\n    }\n  }\n": typeof types.NotificationChannelTypesDocument,
    "\n  mutation CreateNotificationChannel($request: NotificationChannelCreateRequest!) {\n    createNotificationChannel(request: $request) {\n      token\n    }\n  }\n": typeof types.CreateNotificationChannelDocument,
    "\n  mutation UpdateNotificationChannel($token: String!, $request: NotificationChannelUpdateRequest!) {\n    updateNotificationChannel(token: $token, request: $request) {\n      token\n    }\n  }\n": typeof types.UpdateNotificationChannelDocument,
    "\n  mutation DeleteNotificationChannel($token: String!) {\n    deleteNotificationChannel(token: $token)\n  }\n": typeof types.DeleteNotificationChannelDocument,
    "\n  query SmsPreview {\n    smsPreview {\n      available\n      dailyLimit\n      usedToday\n    }\n  }\n": typeof types.SmsPreviewDocument,
    "\n  query SmsAttempts($criteria: NotificationAttemptSearchCriteria!) {\n    notificationAttempts(criteria: $criteria) {\n      results {\n        id\n        attemptedAt\n        channelType\n        status\n        errorCode\n      }\n    }\n  }\n": typeof types.SmsAttemptsDocument,
};
const documents: Documents = {
    "\n  query NotificationPolicies($criteria: NotificationPolicySearchCriteria!) {\n    notificationPolicies(criteria: $criteria) {\n      results {\n        token\n        name\n        enabled\n        rules {\n          severity\n          recipients\n          channel {\n            token\n            enabled\n            channelType\n          }\n        }\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n": types.NotificationPoliciesDocument,
    "\n  query NotificationChannels($criteria: NotificationChannelSearchCriteria!) {\n    notificationChannels(criteria: $criteria) {\n      results {\n        token\n        name\n        channelType\n        enabled\n      }\n      pagination { totalRecords }\n    }\n  }\n": types.NotificationChannelsDocument,
    "\n  mutation CreateNotificationPolicy($request: NotificationPolicyCreateRequest!) {\n    createNotificationPolicy(request: $request) {\n      token\n    }\n  }\n": types.CreateNotificationPolicyDocument,
    "\n  query NotificationPolicyRegistry($criteria: NotificationPolicySearchCriteria!) {\n    notificationPolicies(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        enabled\n        notifyOnClear\n        throttleSeconds\n        escalateAfterSeconds\n        maxEscalations\n        metadata\n        quietHoursTimezone\n        quietHoursSlots\n        quietHoursBypassSeverity\n        createdAt\n        updatedAt\n        rules {\n          id\n          severity\n          recipients\n          channel {\n            token\n            name\n          }\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.NotificationPolicyRegistryDocument,
    "\n  query NotificationPolicyByToken($tokens: [String!]!) {\n    notificationPoliciesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      enabled\n      notifyOnClear\n      throttleSeconds\n      escalateAfterSeconds\n      maxEscalations\n      metadata\n      quietHoursTimezone\n      quietHoursSlots\n      quietHoursBypassSeverity\n      createdAt\n      updatedAt\n      rules {\n        id\n        severity\n        recipients\n        channel {\n          token\n          name\n        }\n      }\n    }\n  }\n": types.NotificationPolicyByTokenDocument,
    "\n  mutation CreateNotificationPolicyRecord($request: NotificationPolicyCreateRequest!) {\n    createNotificationPolicy(request: $request) {\n      token\n      updatedAt\n    }\n  }\n": types.CreateNotificationPolicyRecordDocument,
    "\n  mutation UpdateNotificationPolicy(\n    $token: String!\n    $request: NotificationPolicyUpdateRequest!\n    $expectedUpdatedAt: String\n  ) {\n    updateNotificationPolicy(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      token\n      updatedAt\n    }\n  }\n": types.UpdateNotificationPolicyDocument,
    "\n  mutation DeleteNotificationPolicy($token: String!) {\n    deleteNotificationPolicy(token: $token)\n  }\n": types.DeleteNotificationPolicyDocument,
    "\n  query NotificationChannelRegistry($criteria: NotificationChannelSearchCriteria!) {\n    notificationChannels(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        channelType\n        config\n        hasSecret\n        enabled\n        updatedAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.NotificationChannelRegistryDocument,
    "\n  query NotificationChannelTypes {\n    notificationChannelTypes {\n      id\n      label\n      description\n      available\n    }\n  }\n": types.NotificationChannelTypesDocument,
    "\n  mutation CreateNotificationChannel($request: NotificationChannelCreateRequest!) {\n    createNotificationChannel(request: $request) {\n      token\n    }\n  }\n": types.CreateNotificationChannelDocument,
    "\n  mutation UpdateNotificationChannel($token: String!, $request: NotificationChannelUpdateRequest!) {\n    updateNotificationChannel(token: $token, request: $request) {\n      token\n    }\n  }\n": types.UpdateNotificationChannelDocument,
    "\n  mutation DeleteNotificationChannel($token: String!) {\n    deleteNotificationChannel(token: $token)\n  }\n": types.DeleteNotificationChannelDocument,
    "\n  query SmsPreview {\n    smsPreview {\n      available\n      dailyLimit\n      usedToday\n    }\n  }\n": types.SmsPreviewDocument,
    "\n  query SmsAttempts($criteria: NotificationAttemptSearchCriteria!) {\n    notificationAttempts(criteria: $criteria) {\n      results {\n        id\n        attemptedAt\n        channelType\n        status\n        errorCode\n      }\n    }\n  }\n": types.SmsAttemptsDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query NotificationPolicies($criteria: NotificationPolicySearchCriteria!) {\n    notificationPolicies(criteria: $criteria) {\n      results {\n        token\n        name\n        enabled\n        rules {\n          severity\n          recipients\n          channel {\n            token\n            enabled\n            channelType\n          }\n        }\n      }\n      pagination {\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').NotificationPoliciesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query NotificationChannels($criteria: NotificationChannelSearchCriteria!) {\n    notificationChannels(criteria: $criteria) {\n      results {\n        token\n        name\n        channelType\n        enabled\n      }\n      pagination { totalRecords }\n    }\n  }\n"): typeof import('./graphql').NotificationChannelsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateNotificationPolicy($request: NotificationPolicyCreateRequest!) {\n    createNotificationPolicy(request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').CreateNotificationPolicyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query NotificationPolicyRegistry($criteria: NotificationPolicySearchCriteria!) {\n    notificationPolicies(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        enabled\n        notifyOnClear\n        throttleSeconds\n        escalateAfterSeconds\n        maxEscalations\n        metadata\n        quietHoursTimezone\n        quietHoursSlots\n        quietHoursBypassSeverity\n        createdAt\n        updatedAt\n        rules {\n          id\n          severity\n          recipients\n          channel {\n            token\n            name\n          }\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').NotificationPolicyRegistryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query NotificationPolicyByToken($tokens: [String!]!) {\n    notificationPoliciesByToken(tokens: $tokens) {\n      id\n      token\n      name\n      description\n      enabled\n      notifyOnClear\n      throttleSeconds\n      escalateAfterSeconds\n      maxEscalations\n      metadata\n      quietHoursTimezone\n      quietHoursSlots\n      quietHoursBypassSeverity\n      createdAt\n      updatedAt\n      rules {\n        id\n        severity\n        recipients\n        channel {\n          token\n          name\n        }\n      }\n    }\n  }\n"): typeof import('./graphql').NotificationPolicyByTokenDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateNotificationPolicyRecord($request: NotificationPolicyCreateRequest!) {\n    createNotificationPolicy(request: $request) {\n      token\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').CreateNotificationPolicyRecordDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateNotificationPolicy(\n    $token: String!\n    $request: NotificationPolicyUpdateRequest!\n    $expectedUpdatedAt: String\n  ) {\n    updateNotificationPolicy(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {\n      token\n      updatedAt\n    }\n  }\n"): typeof import('./graphql').UpdateNotificationPolicyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteNotificationPolicy($token: String!) {\n    deleteNotificationPolicy(token: $token)\n  }\n"): typeof import('./graphql').DeleteNotificationPolicyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query NotificationChannelRegistry($criteria: NotificationChannelSearchCriteria!) {\n    notificationChannels(criteria: $criteria) {\n      results {\n        id\n        token\n        name\n        description\n        channelType\n        config\n        hasSecret\n        enabled\n        updatedAt\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').NotificationChannelRegistryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query NotificationChannelTypes {\n    notificationChannelTypes {\n      id\n      label\n      description\n      available\n    }\n  }\n"): typeof import('./graphql').NotificationChannelTypesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateNotificationChannel($request: NotificationChannelCreateRequest!) {\n    createNotificationChannel(request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').CreateNotificationChannelDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateNotificationChannel($token: String!, $request: NotificationChannelUpdateRequest!) {\n    updateNotificationChannel(token: $token, request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').UpdateNotificationChannelDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteNotificationChannel($token: String!) {\n    deleteNotificationChannel(token: $token)\n  }\n"): typeof import('./graphql').DeleteNotificationChannelDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SmsPreview {\n    smsPreview {\n      available\n      dailyLimit\n      usedToday\n    }\n  }\n"): typeof import('./graphql').SmsPreviewDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SmsAttempts($criteria: NotificationAttemptSearchCriteria!) {\n    notificationAttempts(criteria: $criteria) {\n      results {\n        id\n        attemptedAt\n        channelType\n        status\n        errorCode\n      }\n    }\n  }\n"): typeof import('./graphql').SmsAttemptsDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
