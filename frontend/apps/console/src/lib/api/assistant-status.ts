// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Whether the Console assistant (Preview) is offered, and the tenant's own switch. Small and apart
// from the question itself (assistant.ts), because the shell asks this on every page.

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/assistant-status';
import type { AssistantStatusQuery } from '@/gql/assistant-status/graphql';
import { servedAfterUpgrade, unservedField } from './rolling-upgrade';

export type AssistantStatus = AssistantStatusQuery['assistantStatus'];

/** Fires after the tenant's switch was changed here, so the shell shows or hides the assistant at once. */
export const assistantChanges = new EventTarget();

const ASSISTANT_STATUS = graphql(`
  query AssistantStatus {
    assistantStatus { instanceEnabled tenantEnabled }
  }
`);
/** An error, also an older pod's refusal, means that the assistant is not offered. */
export async function getAssistantStatus(): Promise<AssistantStatus> {
  return (await servedAfterUpgrade(unservedField('Query', 'assistantStatus'), () => gql('ai-inference', ASSISTANT_STATUS))).assistantStatus;
}

const SET_ASSISTANT_ENABLED = graphql(`
  mutation SetAssistantEnabled($enabled: Boolean!) {
    setAssistantEnabled(enabled: $enabled) { instanceEnabled tenantEnabled }
  }
`);
export async function setAssistantEnabled(enabled: boolean): Promise<AssistantStatus> {
  const status = (await servedAfterUpgrade(unservedField('Mutation', 'setAssistantEnabled'),
    () => gql('ai-inference', SET_ASSISTANT_ENABLED, { enabled }))).setAssistantEnabled;
  assistantChanges.dispatchEvent(new Event('change'));
  return status;
}
