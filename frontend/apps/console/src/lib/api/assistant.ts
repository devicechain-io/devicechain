// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One question to the Console assistant (Preview). Loaded with the panel.

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/assistant';
import type { AskAssistantMutation } from '@/gql/assistant/graphql';
import { servedAfterUpgrade, unservedField } from './rolling-upgrade';

export type AssistantAnswer = AskAssistantMutation['askAssistant'];
export type AssistantPart = AssistantAnswer['parts'][number];
export type AssistantStatusPart = NonNullable<AssistantPart['status']>;
export type AssistantDevice = AssistantStatusPart['device'];
export type AssistantAlarms = NonNullable<AssistantPart['alarms']>;
export type AssistantRules = NonNullable<AssistantPart['rules']>;
export type AssistantText = NonNullable<AssistantDevice['name']>;

const ASK_ASSISTANT = graphql(`
  mutation AskAssistant($question: String!, $locale: String) {
    askAssistant(question: $question, locale: $locale) {
      outcome
      parts {
        read device nameContains deviceType rule profile known absent
        status {
          device { ...AssistantDeviceFields }
          stateKnown
          state { active presenceSource lastConnectTime lastDisconnectTime lastActivityTime }
          readings {
            rows { name { value source } unit { value source } value textValue { value source } occurredTime }
            total
          }
          alarms { ...AssistantAlarmFields }
        }
        devices { rows { ...AssistantDeviceFields } total }
        alarms { ...AssistantAlarmFields }
        rules {
          rows {
            token profile name { value source } description { value source } definition { value source }
            enabledInDraft publication activeVersion updatedAt group groupVersion
          }
          total
        }
      }
    }
  }
  fragment AssistantDeviceFields on AssistantDevice {
    token deviceType name { value source } description { value source } externalId { value source }
  }
  fragment AssistantAlarmFields on AssistantAlarms {
    rows {
      token device state severity acknowledged raisedTime key { value source } metric { value source }
      lastValue holdKnown heldUntil
    }
    total
  }
`);
/** Asks once and never again by itself: every question costs one of the tenant's day. */
export async function askAssistant(question: string, locale: string, signal: AbortSignal): Promise<AssistantAnswer> {
  return (await servedAfterUpgrade(unservedField('Mutation', 'askAssistant'),
    () => gql('ai-inference', ASK_ASSISTANT, { question, locale }, { signal }))).askAssistant;
}
