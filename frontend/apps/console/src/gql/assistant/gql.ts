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
    "\n  mutation AskAssistant($question: String!, $locale: String) {\n    askAssistant(question: $question, locale: $locale) {\n      outcome\n      parts {\n        read device nameContains deviceType rule profile known absent\n        status {\n          device { ...AssistantDeviceFields }\n          stateKnown\n          state { active presenceSource lastConnectTime lastDisconnectTime lastActivityTime }\n          readings {\n            rows { name { value source } unit { value source } value textValue { value source } occurredTime }\n            total\n          }\n          alarms { ...AssistantAlarmFields }\n        }\n        devices { rows { ...AssistantDeviceFields } total }\n        alarms { ...AssistantAlarmFields }\n        rules {\n          rows {\n            token profile name { value source } description { value source } definition { value source }\n            enabledInDraft publication activeVersion updatedAt group groupVersion\n          }\n          total\n        }\n      }\n    }\n  }\n  fragment AssistantDeviceFields on AssistantDevice {\n    token deviceType name { value source } description { value source } externalId { value source }\n  }\n  fragment AssistantAlarmFields on AssistantAlarms {\n    rows {\n      token device state severity acknowledged raisedTime key { value source } metric { value source }\n      lastValue holdKnown heldUntil\n    }\n    total\n  }\n": typeof types.AskAssistantDocument,
};
const documents: Documents = {
    "\n  mutation AskAssistant($question: String!, $locale: String) {\n    askAssistant(question: $question, locale: $locale) {\n      outcome\n      parts {\n        read device nameContains deviceType rule profile known absent\n        status {\n          device { ...AssistantDeviceFields }\n          stateKnown\n          state { active presenceSource lastConnectTime lastDisconnectTime lastActivityTime }\n          readings {\n            rows { name { value source } unit { value source } value textValue { value source } occurredTime }\n            total\n          }\n          alarms { ...AssistantAlarmFields }\n        }\n        devices { rows { ...AssistantDeviceFields } total }\n        alarms { ...AssistantAlarmFields }\n        rules {\n          rows {\n            token profile name { value source } description { value source } definition { value source }\n            enabledInDraft publication activeVersion updatedAt group groupVersion\n          }\n          total\n        }\n      }\n    }\n  }\n  fragment AssistantDeviceFields on AssistantDevice {\n    token deviceType name { value source } description { value source } externalId { value source }\n  }\n  fragment AssistantAlarmFields on AssistantAlarms {\n    rows {\n      token device state severity acknowledged raisedTime key { value source } metric { value source }\n      lastValue holdKnown heldUntil\n    }\n    total\n  }\n": types.AskAssistantDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AskAssistant($question: String!, $locale: String) {\n    askAssistant(question: $question, locale: $locale) {\n      outcome\n      parts {\n        read device nameContains deviceType rule profile known absent\n        status {\n          device { ...AssistantDeviceFields }\n          stateKnown\n          state { active presenceSource lastConnectTime lastDisconnectTime lastActivityTime }\n          readings {\n            rows { name { value source } unit { value source } value textValue { value source } occurredTime }\n            total\n          }\n          alarms { ...AssistantAlarmFields }\n        }\n        devices { rows { ...AssistantDeviceFields } total }\n        alarms { ...AssistantAlarmFields }\n        rules {\n          rows {\n            token profile name { value source } description { value source } definition { value source }\n            enabledInDraft publication activeVersion updatedAt group groupVersion\n          }\n          total\n        }\n      }\n    }\n  }\n  fragment AssistantDeviceFields on AssistantDevice {\n    token deviceType name { value source } description { value source } externalId { value source }\n  }\n  fragment AssistantAlarmFields on AssistantAlarms {\n    rows {\n      token device state severity acknowledged raisedTime key { value source } metric { value source }\n      lastValue holdKnown heldUntil\n    }\n    total\n  }\n"): typeof import('./graphql').AskAssistantDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
