// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The assistant's offer to propose acknowledging one alarm (Preview). Loaded with the panel. It goes
// to user-management, never to the assistant: what it answers is no part of any question.

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/assistant-ack';
import type { ProposeAssistantAlarmAckMutation, ProposeAssistantAlarmAckMutationVariables } from '@/gql/assistant-ack/graphql';
import { serverErrorCode } from '@/i18n/signInError';
import { isAvailableAfterUpgrade, servedAfterUpgrade, unservedField } from './rolling-upgrade';

export type AckOutcome = ProposeAssistantAlarmAckMutation['proposeAssistantAlarmAck'];

const PROPOSE = graphql(`
  mutation ProposeAssistantAlarmAck($alarmToken: String!, $requestId: String!, $dryRun: Boolean!, $expectedDigest: String) {
    proposeAssistantAlarmAck(alarmToken: $alarmToken, requestId: $requestId, dryRun: $dryRun, expectedDigest: $expectedDigest) {
      status verdict reasons digest requiredApprovals expiresAt proposalToken proposalState
      preview { alarmToken deviceToken deviceName raisedTime severity }
    }
  }
`);
const send = async (call: ProposeAssistantAlarmAckMutationVariables) =>
  (await servedAfterUpgrade(unservedField('Mutation', 'proposeAssistantAlarmAck'), () => gql('user-management', PROPOSE, call))).proposeAssistantAlarmAck;

/** Reads what would be proposed. It stores nothing. */
export const checkAlarmAck = (alarmToken: string, requestId: string) => send({ alarmToken, requestId, dryRun: true });
/** Proposes what was checked. The same three values again recover the receipt of a proposal whose answer was lost. */
export const submitAlarmAck = (alarmToken: string, requestId: string, expectedDigest: string) =>
  send({ alarmToken, requestId, dryRun: false, expectedDigest });

/**
 * What a failed call means: it is not to be had here (`closed`), the alarm is no longer as it was
 * checked (`changed`), the server stored nothing (`refused`), or nobody knows (`unknown`), which is
 * everything the server did not answer in so many words.
 */
export type AckFault = 'closed' | 'changed' | 'refused' | 'unknown';
const FAULTS: Record<string, AckFault> = {
  ASSISTANT_DISABLED: 'closed', FORBIDDEN: 'closed', AGENT_ONLY: 'closed', SERVICE_TOKEN_REFUSED: 'closed',
  SCOPED_GRANT_NOT_SUPPORTED: 'closed', PROPOSER_NOT_IN_STANDING: 'closed',
  DEPENDENCY_CHANGED: 'changed', CONFLICT: 'changed',
  ASSISTANT_UNAVAILABLE: 'refused', POLICY_UNAVAILABLE: 'refused', FENCE_CLOSED: 'refused', FENCE_UNAVAILABLE: 'refused', BAD_USER_INPUT: 'refused',
};
export const ackFault = (error: unknown): AckFault =>
  isAvailableAfterUpgrade(error) ? 'closed' : FAULTS[serverErrorCode(error) ?? ''] ?? 'unknown';
