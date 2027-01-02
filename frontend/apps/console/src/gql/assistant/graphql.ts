/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** (Preview: may change in a minor release.) What came of a question. */
export type AssistantOutcome =
  /** (Preview: may change in a minor release.) The reads were made. A part can still be unknown. */
  | 'ANSWERED'
  /** (Preview: may change in a minor release.) The assistant has no read that answers the question. */
  | 'CANNOT_ANSWER'
  /** (Preview: may change in a minor release.) The model did not reply with a usable plan, so nothing was read. Asking in other words can help. */
  | 'NOT_UNDERSTOOD';

/** (Preview: may change in a minor release.) What a drafted rule's profile says about publishing. No value says that the rule runs. */
export type AssistantPublication =
  /** (Preview: may change in a minor release.) The profile has no active version, so none of its rules can run. */
  | 'NEVER_PUBLISHED'
  /** (Preview: may change in a minor release.) Devices use the profile's active version, whose rules may differ from this draft or lack this rule. */
  | 'PUBLISHED_VERSION_MAY_DIFFER';

/** (Preview: may change in a minor release.) What one part of an answer read. */
export type AssistantRead =
  /** (Preview: may change in a minor release.) The newest 25 active alarms. */
  | 'ACTIVE_ALARMS'
  /** (Preview: may change in a minor release.) The first 25 devices that match. */
  | 'DEVICES'
  /** (Preview: may change in a minor release.) One device with its connection state, latest readings and active alarms. */
  | 'DEVICE_STATUS'
  /** (Preview: may change in a minor release.) One detection rule as drafted. */
  | 'DRAFT_RULE'
  /** (Preview: may change in a minor release.) The first 25 detection rules as drafted. */
  | 'DRAFT_RULES';

/** (Preview: may change in a minor release.) Where a text comes from. */
export type AssistantTextSource =
  /** (Preview: may change in a minor release.) It may come from a device. A person can have entered it too, such as the name of a device. */
  | 'DEVICE'
  /** (Preview: may change in a minor release.) It comes from the tenant's configuration. */
  | 'OPERATOR';

export type AskAssistantMutationVariables = Exact<{
  question: string;
  locale?: string | null | undefined;
}>;


export type AskAssistantMutation = { askAssistant: { outcome: AssistantOutcome, parts: Array<{ read: AssistantRead, device: string | null, nameContains: string | null, deviceType: string | null, rule: string | null, profile: string | null, known: boolean, absent: boolean, status: { stateKnown: boolean, device: { token: string, deviceType: string | null, name: { value: string, source: AssistantTextSource } | null, description: { value: string, source: AssistantTextSource } | null, externalId: { value: string, source: AssistantTextSource } | null }, state: { active: boolean, presenceSource: string, lastConnectTime: string | null, lastDisconnectTime: string | null, lastActivityTime: string | null } | null, readings: { total: number, rows: Array<{ value: number | null, occurredTime: string, name: { value: string, source: AssistantTextSource } | null, unit: { value: string, source: AssistantTextSource } | null, textValue: { value: string, source: AssistantTextSource } | null }> } | null, alarms: { total: number, rows: Array<{ token: string, device: string | null, state: string, severity: string, acknowledged: boolean, raisedTime: string | null, lastValue: number | null, holdKnown: boolean, heldUntil: string | null, key: { value: string, source: AssistantTextSource } | null, metric: { value: string, source: AssistantTextSource } | null }> } | null } | null, devices: { total: number, rows: Array<{ token: string, deviceType: string | null, name: { value: string, source: AssistantTextSource } | null, description: { value: string, source: AssistantTextSource } | null, externalId: { value: string, source: AssistantTextSource } | null }> } | null, alarms: { total: number, rows: Array<{ token: string, device: string | null, state: string, severity: string, acknowledged: boolean, raisedTime: string | null, lastValue: number | null, holdKnown: boolean, heldUntil: string | null, key: { value: string, source: AssistantTextSource } | null, metric: { value: string, source: AssistantTextSource } | null }> } | null, rules: { total: number, rows: Array<{ token: string, profile: string, enabledInDraft: boolean, publication: AssistantPublication, activeVersion: number | null, updatedAt: string | null, group: string | null, groupVersion: number | null, name: { value: string, source: AssistantTextSource } | null, description: { value: string, source: AssistantTextSource } | null, definition: { value: string, source: AssistantTextSource } | null }> } | null }> } };

export type AssistantDeviceFieldsFragment = { token: string, deviceType: string | null, name: { value: string, source: AssistantTextSource } | null, description: { value: string, source: AssistantTextSource } | null, externalId: { value: string, source: AssistantTextSource } | null };

export type AssistantAlarmFieldsFragment = { total: number, rows: Array<{ token: string, device: string | null, state: string, severity: string, acknowledged: boolean, raisedTime: string | null, lastValue: number | null, holdKnown: boolean, heldUntil: string | null, key: { value: string, source: AssistantTextSource } | null, metric: { value: string, source: AssistantTextSource } | null }> };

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
export const AssistantDeviceFieldsFragmentDoc = new TypedDocumentString(`
    fragment AssistantDeviceFields on AssistantDevice {
  token
  deviceType
  name {
    value
    source
  }
  description {
    value
    source
  }
  externalId {
    value
    source
  }
}
    `, {"fragmentName":"AssistantDeviceFields"}) as unknown as TypedDocumentString<AssistantDeviceFieldsFragment, unknown>;
export const AssistantAlarmFieldsFragmentDoc = new TypedDocumentString(`
    fragment AssistantAlarmFields on AssistantAlarms {
  rows {
    token
    device
    state
    severity
    acknowledged
    raisedTime
    key {
      value
      source
    }
    metric {
      value
      source
    }
    lastValue
    holdKnown
    heldUntil
  }
  total
}
    `, {"fragmentName":"AssistantAlarmFields"}) as unknown as TypedDocumentString<AssistantAlarmFieldsFragment, unknown>;
export const AskAssistantDocument = new TypedDocumentString(`
    mutation AskAssistant($question: String!, $locale: String) {
  askAssistant(question: $question, locale: $locale) {
    outcome
    parts {
      read
      device
      nameContains
      deviceType
      rule
      profile
      known
      absent
      status {
        device {
          ...AssistantDeviceFields
        }
        stateKnown
        state {
          active
          presenceSource
          lastConnectTime
          lastDisconnectTime
          lastActivityTime
        }
        readings {
          rows {
            name {
              value
              source
            }
            unit {
              value
              source
            }
            value
            textValue {
              value
              source
            }
            occurredTime
          }
          total
        }
        alarms {
          ...AssistantAlarmFields
        }
      }
      devices {
        rows {
          ...AssistantDeviceFields
        }
        total
      }
      alarms {
        ...AssistantAlarmFields
      }
      rules {
        rows {
          token
          profile
          name {
            value
            source
          }
          description {
            value
            source
          }
          definition {
            value
            source
          }
          enabledInDraft
          publication
          activeVersion
          updatedAt
          group
          groupVersion
        }
        total
      }
    }
  }
}
    fragment AssistantDeviceFields on AssistantDevice {
  token
  deviceType
  name {
    value
    source
  }
  description {
    value
    source
  }
  externalId {
    value
    source
  }
}
fragment AssistantAlarmFields on AssistantAlarms {
  rows {
    token
    device
    state
    severity
    acknowledged
    raisedTime
    key {
      value
      source
    }
    metric {
      value
      source
    }
    lastValue
    holdKnown
    heldUntil
  }
  total
}`) as unknown as TypedDocumentString<AskAssistantMutation, AskAssistantMutationVariables>;