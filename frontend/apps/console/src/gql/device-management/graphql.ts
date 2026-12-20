/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** (Preview: may change in a minor release.) The kind of action an agent proposal asks for. */
export type AgentProposalKind =
  /** (Preview: may change in a minor release.) Acknowledge alarms. */
  | 'ALARM_ACK'
  /** (Preview: may change in a minor release.) Clear alarms. */
  | 'ALARM_CLEAR';

/** (Preview: may change in a minor release.) Filters for listing agent proposals. */
export type AgentProposalSearchCriteria = {
  /** (Preview: may change in a minor release.) Only proposals of this kind. */
  kind?: AgentProposalKind | null | undefined;
  /** (Preview: may change in a minor release.) The page to return, starting at 1. */
  pageNumber: number;
  /** (Preview: may change in a minor release.) How many proposals a page holds. */
  pageSize: number;
  /** (Preview: may change in a minor release.) Only proposals in this state. */
  state?: AgentProposalState | null | undefined;
};

/** (Preview: may change in a minor release.) Where an agent proposal is in its life. */
export type AgentProposalState =
  /** (Preview: may change in a minor release.) Withdrawn by the agent that proposed it. */
  | 'CANCELLED'
  /** (Preview: may change in a minor release.) Approved and carried out. */
  | 'EXECUTED'
  /** (Preview: may change in a minor release.) Nobody approved it before it expired. */
  | 'EXPIRED'
  /** (Preview: may change in a minor release.) Ended by an agent-actions switch being turned off. */
  | 'KILLED'
  /** (Preview: may change in a minor release.) Waiting for people to approve it. The only state that changes. */
  | 'PROPOSED'
  /** (Preview: may change in a minor release.) The tenant's agent policy, or a check made when a person approved it, refused it. The reasons say why. */
  | 'REFUSED'
  /** (Preview: may change in a minor release.) A person rejected it. */
  | 'REJECTED';

/**
 * An anchor to filter alarms by: the alarms of one customer, area or asset, as stamped when each
 * alarm cycle began. An alarm stays under the area its device was in when the alarm was raised,
 * even after the device moves; a device sold or moved raises its NEXT alarm under the new
 * anchors. For a member whose access is limited to some customers the answer is also limited to
 * the alarms of that member's own devices, so a shared area counts only the member's own. A
 * customer outside that member's access is refused (FORBIDDEN); an area or asset none of its
 * devices raised in answers nothing.
 */
export type AlarmAnchor = {
  /** Token of the entity, unique within the tenant. */
  token: string;
  /** Entity class: customer, area or asset. Any other value is an error. */
  type: string;
};

/**
 * Criteria for searching alarms. Every facet is optional and they AND together. originatorType and
 * originatorToken restrict to one entity.
 */
export type AlarmSearchCriteria = {
  /** True selects acknowledged alarms and false unacknowledged ones. Omit for either. */
  acknowledged?: boolean | null | undefined;
  /** Only alarms with this alarm key. */
  alarmKey?: string | null | undefined;
  /** Only alarms stamped with this anchor (see AlarmAnchor). */
  anchor?: AlarmAnchor | null | undefined;
  /**
   * Only alarms raised on a device of this type, by the type's token. An unknown token finds
   * nothing. A member whose access is limited to some customers matches only the devices its
   * scope owns, so an alarm it can see on a device it no longer owns is under no type.
   */
  deviceType?: string | null | undefined;
  /**
   * Only alarms raised at or before this instant (inclusive), as an RFC 3339 timestamp. With
   * startTime, this keeps the alarms whose span overlaps the range. An alarm row holds its
   * latest raise only, so an earlier raise of the same alarm is not found by any range. Omit for
   * no upper bound. A value that is not RFC 3339 is an error.
   */
  endTime?: string | null | undefined;
  /** Only alarms of this originator, by its token. An unknown token finds nothing. */
  originatorToken?: string | null | undefined;
  /** Entity type of the originator, for example device. Required when originatorToken is set. */
  originatorType?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
  /** True selects current cycles raised under suppression; false selects cycles without a stamp. Omit for either. */
  raisedDuringSuppression?: boolean | null | undefined;
  /** Only alarms at this severity: CRITICAL, MAJOR, MINOR, WARNING or INDETERMINATE. */
  severity?: string | null | undefined;
  /**
   * Only alarms active at some point at or after this instant (inclusive), as an RFC 3339
   * timestamp: still active, or cleared at or after it. An alarm raised earlier that was still
   * active then is included. Omit for no lower bound. A value that is not RFC 3339 is an error.
   */
  startTime?: string | null | undefined;
  /** Only alarms in this state: ACTIVE or CLEARED. */
  state?: string | null | undefined;
};

/** Data required to create an area. */
export type AreaCreateRequest = {
  /** Token of the area type to create it under. An unknown token is refused. */
  areaTypeToken: string;
  /** The token of the geofence that bounds the area. It must name an existing fence. */
  boundaryFenceToken?: string | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /** Identifier for the new area, unique within the tenant. Cannot be changed later. */
  token: string;
};

/** Criteria for listing areas. */
export type AreaSearchCriteria = {
  /** Only areas of the area type with this token. Omit for every area. */
  areaTypeToken?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/** Data required to create an area type. */
export type AreaTypeCreateRequest = {
  /** Background colour to display the area type with, up to 32 characters. Not validated. */
  backgroundColor?: string | null | undefined;
  /** Border colour to display the area type with, up to 32 characters. Not validated. */
  borderColor?: string | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Foreground (text) colour to display the area type with, up to 32 characters. Not validated. */
  foregroundColor?: string | null | undefined;
  /** Name of an icon representing the area type, up to 128 characters. Not checked against any icon set. */
  icon?: string | null | undefined;
  /** URL of an image representing the area type, up to 512 characters. */
  imageUrl?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * The classes an entity of this type is, as CURIEs (for example sdm-streetlighting:Streetlight)
   * or full IRIs inside an enabled vocabulary. Each must be a CLASS of a pack the tenant has
   * enabled, or a term under a custom prefix it declared; at most 8. A term outside the
   * enabled vocabularies, of the wrong kind, deprecated, or malformed fails the request with
   * INVALID_ARGUMENT naming it. Stored as expanded IRIs. Omit for none.
   */
  semanticTypes?: Array<string> | null | undefined;
  /** Identifier for the new area type, unique within the tenant. Cannot be changed later. */
  token: string;
};

/** Criteria for listing area types. */
export type AreaTypeSearchCriteria = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update of an area type. Each field has three states: omit it to keep the stored value,
 * send null to clear it, or send a value to set it. There is no token field: the mutation's token
 * argument names the record, so a token cannot be moved.
 */
export type AreaTypeUpdateRequest = {
  /** Background colour; null clears it. */
  backgroundColor?: string | null | undefined;
  /** Border colour; null clears it. */
  borderColor?: string | null | undefined;
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /** Foreground colour; null clears it. */
  foregroundColor?: string | null | undefined;
  /** Icon name; null clears it. */
  icon?: string | null | undefined;
  /** Image URL; null clears it. */
  imageUrl?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
  /**
   * New classes, replacing the stored ones: null or an empty list clears them. Omit to leave
   * them alone. Validated as on create; only a request that names this field is validated.
   */
  semanticTypes?: Array<string> | null | undefined;
};

/**
 * A partial update of an area. Each field has three states: omit it to keep the stored value, send
 * null to clear it, or send a value to set it. There is no token field: the mutation's token argument
 * names the record, so a token cannot be moved.
 */
export type AreaUpdateRequest = {
  /**
   * Re-points the area at a different area type. Omit to keep the current one. Null is refused,
   * because every area must reference a type, and so is an unknown token; a refusal writes nothing.
   */
  areaTypeToken?: string | null | undefined;
  /**
   * Links the area to the geofence that bounds it: omit to keep the link, send null to remove
   * it, send a token to set it. The token must name an existing fence.
   */
  boundaryFenceToken?: string | null | undefined;
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
};

/** Data required to create an asset. */
export type AssetCreateRequest = {
  /** Token of the asset type to create it under. An unknown token is refused. */
  assetTypeToken: string;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * The asset's property document, validated against the asset type's active published contract
   * before anything is written. Refused when the type has no published contract, when a key is not
   * declared, when a value does not fit its declared type, bounds or allowed values, or when a
   * required property is missing; a refusal is total, so no asset is created.
   */
  properties?: string | null | undefined;
  /** Identifier for the new asset, unique within the tenant. Cannot be changed later. */
  token: string;
};

/** Criteria for listing assets. */
export type AssetSearchCriteria = {
  /** Only assets of the asset type with this token. Omit for every asset. */
  assetTypeToken?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/** Data required to create an asset type. */
export type AssetTypeCreateRequest = {
  /** Background colour to display the asset type with, up to 32 characters. Not validated. */
  backgroundColor?: string | null | undefined;
  /** Border colour to display the asset type with, up to 32 characters. Not validated. */
  borderColor?: string | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Foreground (text) colour to display the asset type with, up to 32 characters. Not validated. */
  foregroundColor?: string | null | undefined;
  /** Name of an icon representing the asset type, up to 128 characters. Not checked against any icon set. */
  icon?: string | null | undefined;
  /** URL of an image representing the asset type, up to 512 characters. */
  imageUrl?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * The draft property contract, as on AssetType.propertySchema. Refused if it is not a JSON array
   * of descriptors, if it carries a key no descriptor declares (so a mistyped key is refused rather
   * than dropped), or if it declares a contract nothing could satisfy, such as a duplicate name, an
   * unknown data type or a default outside its own enum.
   */
  propertySchema?: string | null | undefined;
  /**
   * The classes an entity of this type is, as CURIEs (for example sdm-streetlighting:Streetlight)
   * or full IRIs inside an enabled vocabulary. Each must be a CLASS of a pack the tenant has
   * enabled, or a term under a custom prefix it declared; at most 8. A term outside the
   * enabled vocabularies, of the wrong kind, deprecated, or malformed fails the request with
   * INVALID_ARGUMENT naming it. Stored as expanded IRIs. Omit for none.
   */
  semanticTypes?: Array<string> | null | undefined;
  /** Identifier for the new asset type, unique within the tenant. Cannot be changed later. */
  token: string;
};

/** Criteria for listing asset types. */
export type AssetTypeSearchCriteria = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update of an asset type. Each field has three states: omit it to keep the stored value,
 * send null to clear it, or send a value to set it. There is no token field: the mutation's token
 * argument names the record, so a token cannot be moved.
 */
export type AssetTypeUpdateRequest = {
  /** Background colour; null clears it. */
  backgroundColor?: string | null | undefined;
  /** Border colour; null clears it. */
  borderColor?: string | null | undefined;
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /** Foreground colour; null clears it. */
  foregroundColor?: string | null | undefined;
  /** Icon name; null clears it. */
  icon?: string | null | undefined;
  /** Image URL; null clears it. */
  imageUrl?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
  /**
   * Replaces the draft property contract wholesale; null withdraws it. Omit to keep the stored
   * draft. Validated as on create, and a refusal writes nothing.
   */
  propertySchema?: string | null | undefined;
  /**
   * New classes, replacing the stored ones: null or an empty list clears them. Omit to leave
   * them alone. Validated as on create; only a request that names this field is validated.
   */
  semanticTypes?: Array<string> | null | undefined;
};

/**
 * A partial update of an asset. Each field has three states: omit it to keep the stored value, send
 * null to clear it, or send a value to set it. There is no token field: the mutation's token argument
 * names the record, so a token cannot be moved.
 */
export type AssetUpdateRequest = {
  /**
   * Re-points the asset at a different asset type. Omit to keep the current one. Null is refused,
   * because every asset must reference a type, and so is an unknown token; a refusal writes nothing.
   */
  assetTypeToken?: string | null | undefined;
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
  /**
   * Replaces the asset's property document wholesale; null clears it. Omit to keep what is stored.
   * Omitting it does not skip the check: moving to another asset type re-validates the properties
   * the asset already carries against that type's contract.
   */
  properties?: string | null | undefined;
};

/**
 * Criteria for querying the audit journal. Every filter is optional; a bounded startTime and endTime
 * range is recommended.
 */
export type AuditEventSearchCriteria = {
  /** Only entries whose actor contains this text. The match ignores case. At most 256 bytes; longer input is refused with LIMIT_EXCEEDED. */
  actor?: string | null | undefined;
  /** Only entries of this category: mutation or auth. */
  category?: string | null | undefined;
  /** Only entries at or before this instant, as an RFC 3339 timestamp. */
  endTime?: string | null | undefined;
  /** Only entries that affected the row with this primary key. */
  entityPk?: string | null | undefined;
  /** Only entries of this operation: create, update or delete. */
  operation?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
  /** Only entries at or after this instant, as an RFC 3339 timestamp. */
  startTime?: string | null | undefined;
  /** Only entries that mutated this table. */
  tableName?: string | null | undefined;
};

/** The door through which a rule draft was saved. The door is declared by the client that saves the rule, so it is advisory origin metadata, not proof of how the content was produced and not proof of human review. Recorded doors are only ever added to, so a later save through another door never removes one, DESCRIBE included. */
export type AuthoredVia =
  /** Saved through the API by a client that declared no door. This is the default. */
  | 'API'
  /** Saved from the console's visual automation canvas. */
  | 'CANVAS'
  /** Drafted through the natural-language Describe door, which uses AI assistance, and then saved. */
  | 'DESCRIBE'
  /** Saved from the console's rule form. */
  | 'FORM'
  /** Saved by dcctl product apply from a product bundle. */
  | 'PRODUCT_AS_CODE'
  /** Saved before doors were recorded, so the door is not known. */
  | 'UNKNOWN';

/** (Preview: may change in a minor release.) An activation change made outside review. */
export type AutomationReviewBreakGlassAction =
  /** (Preview: may change in a minor release.) Moving a device out of a protected type. */
  | 'MOVE_DEVICE'
  /** (Preview: may change in a minor release.) Changing the profile bound to a type. */
  | 'REPOINT_TYPE'
  /** (Preview: may change in a minor release.) Changing the active profile version. */
  | 'ROLLBACK';

/** (Preview: may change in a minor release.) Automation review ChangeKind vocabulary. */
export type AutomationReviewChangeKind =
  /** (Preview: may change in a minor release.) An intent exists only in the draft. */
  | 'ADDED'
  /** (Preview: may change in a minor release.) Content changed. */
  | 'CONTENT_CHANGED'
  /** (Preview: may change in a minor release.) An intent exists only in the baseline. */
  | 'REMOVED'
  /** (Preview: may change in a minor release.) A paired intent occurs at a different time. */
  | 'SHIFTED';

/** (Preview: may change in a minor release.) AutomationReviewExpectationInputValue parameters. */
export type AutomationReviewExpectationInputValue = {
  /** (Preview: may change in a minor release.) One rule-test expectation as JSON, using the event-processing expectation vocabulary. */
  expect: string;
  /** (Preview: may change in a minor release.) The expectation name. */
  name?: string | null | undefined;
  /** (Preview: may change in a minor release.) The window to which this expectation applies. */
  window: AutomationReviewWindowRole;
};

/** (Preview: may change in a minor release.) Automation review Kind vocabulary. */
export type AutomationReviewKind =
  /** (Preview: may change in a minor release.) No automation change. */
  | 'NO_AUTOMATION_CHANGE'
  /** (Preview: may change in a minor release.) Rule change. */
  | 'RULE_CHANGE'
  /** (Preview: may change in a minor release.) Unreviewable. */
  | 'UNREVIEWABLE';

/** (Preview: may change in a minor release.) Automation review Outcome vocabulary. */
export type AutomationReviewOutcome =
  /** (Preview: may change in a minor release.) Failed. */
  | 'FAILED'
  /** (Preview: may change in a minor release.) Inconclusive. */
  | 'INCONCLUSIVE'
  /** (Preview: may change in a minor release.) No automation change. */
  | 'NO_AUTOMATION_CHANGE'
  /** (Preview: may change in a minor release.) Passed. */
  | 'PASSED';

/** (Preview: may change in a minor release.) The lifecycle of a proposed policy change. */
export type AutomationReviewPolicyChangeState =
  /** (Preview: may change in a minor release.) The proposal has taken effect. */
  | 'APPLIED'
  /** (Preview: may change in a minor release.) The proposal was cancelled. */
  | 'CANCELLED'
  /** (Preview: may change in a minor release.) Waiting for approval or a permitted delay. */
  | 'PENDING'
  /** (Preview: may change in a minor release.) A later policy change replaced this proposal. */
  | 'SUPERSEDED';

/** (Preview: may change in a minor release.) Requested automation protection settings; omitted optional fields use their defaults. */
export type AutomationReviewPolicyInput = {
  /** (Preview: may change in a minor release.) Whether creators and authors may approve; defaults to false. */
  allowSelfApproval?: boolean | null | undefined;
  /** (Preview: may change in a minor release.) Approval lifetime in seconds; defaults to 86400. */
  approvalTtlSeconds?: number | null | undefined;
  /** (Preview: may change in a minor release.) Whether publishing requires review. */
  required: boolean;
  /** (Preview: may change in a minor release.) Required approvals; defaults to 1. */
  requiredApprovals?: number | null | undefined;
  /** (Preview: may change in a minor release.) Maximum second-factor age in seconds; defaults to 900. */
  stepUpMaxAgeSeconds?: number | null | undefined;
};

/** (Preview: may change in a minor release.) Automation review ProfileChangeArea vocabulary. */
export type AutomationReviewProfileChangeArea =
  /** (Preview: may change in a minor release.) Command. */
  | 'COMMAND'
  /** (Preview: may change in a minor release.) Configuration. */
  | 'CONFIGURATION'
  /** (Preview: may change in a minor release.) Decoder. */
  | 'DECODER'
  /** (Preview: may change in a minor release.) Location. */
  | 'LOCATION'
  /** (Preview: may change in a minor release.) Metric. */
  | 'METRIC'
  /** (Preview: may change in a minor release.) Rule. */
  | 'RULE'
  /** (Preview: may change in a minor release.) Semantics. */
  | 'SEMANTICS';

/** (Preview: may change in a minor release.) Automation review ProfileChangeType vocabulary. */
export type AutomationReviewProfileChangeType =
  /** (Preview: may change in a minor release.) A profile element was added. */
  | 'ADDED'
  /** (Preview: may change in a minor release.) Modified. */
  | 'MODIFIED'
  /** (Preview: may change in a minor release.) A profile element was removed. */
  | 'REMOVED';

/** (Preview: may change in a minor release.) Profile, lifecycle, draft matching and paging filters. */
export type AutomationReviewSearchCriteria = {
  /** (Preview: may change in a minor release.) Only reviews whose draft digest matches, or does not match, the current draft. */
  matchingCurrentDraft?: boolean | null | undefined;
  /** (Preview: may change in a minor release.) The page to return, starting at 1. */
  pageNumber: number;
  /** (Preview: may change in a minor release.) The number of reviews per page. */
  pageSize: number;
  /** (Preview: may change in a minor release.) The profile whose draft is reviewed. */
  profileToken: string;
  /** (Preview: may change in a minor release.) The current review lifecycle state. */
  state?: AutomationReviewState | null | undefined;
};

/** (Preview: may change in a minor release.) Automation review StartState vocabulary. */
export type AutomationReviewStartState =
  /** (Preview: may change in a minor release.) Clear. */
  | 'CLEAR'
  /** (Preview: may change in a minor release.) Raised. */
  | 'RAISED'
  /** (Preview: may change in a minor release.) Unknown. */
  | 'UNKNOWN';

/** (Preview: may change in a minor release.) Automation review State vocabulary. */
export type AutomationReviewState =
  /** (Preview: may change in a minor release.) Approved. */
  | 'APPROVED'
  /** (Preview: may change in a minor release.) Consumed. */
  | 'CONSUMED'
  /** (Preview: may change in a minor release.) Expired. */
  | 'EXPIRED'
  /** (Preview: may change in a minor release.) Ran. */
  | 'RAN'
  /** (Preview: may change in a minor release.) Rejected. */
  | 'REJECTED';

/** (Preview: may change in a minor release.) Automation review Verdict vocabulary. */
export type AutomationReviewVerdict =
  /** (Preview: may change in a minor release.) Fail. */
  | 'FAIL'
  /** (Preview: may change in a minor release.) Inconclusive. */
  | 'INCONCLUSIVE'
  /** (Preview: may change in a minor release.) Pass. */
  | 'PASS';

/** (Preview: may change in a minor release.) AutomationReviewWindowInput parameters. */
export type AutomationReviewWindowInput = {
  /** (Preview: may change in a minor release.) RFC3339 timestamp; invalid timestamps are invalid arguments. */
  end: string;
  /** (Preview: may change in a minor release.) Whether this is the incident or normal window. */
  role: AutomationReviewWindowRole;
  /** (Preview: may change in a minor release.) RFC3339 timestamp; invalid timestamps are invalid arguments. */
  start: string;
};

/** (Preview: may change in a minor release.) Automation review WindowRole vocabulary. */
export type AutomationReviewWindowRole =
  /** (Preview: may change in a minor release.) Incident. */
  | 'INCIDENT'
  /** (Preview: may change in a minor release.) Normal. */
  | 'NORMAL';

/** The change a config.set operation makes: one declared SHARED configuration key, set or unset. */
export type BulkChangeConfigSetInput = {
  /** The configuration key. */
  key: string;
  /** Remove the key instead of setting it. */
  unset?: boolean | null | undefined;
  /** The value, as text. Omit when unsetting. */
  value?: string | null | undefined;
  /** STRING, LONG, DOUBLE, BOOLEAN or JSON. Omit when unsetting. */
  valueType?: string | null | undefined;
};

/** A request to plan or create a bulk change. */
export type BulkChangeCreateRequest = {
  /** The change, for kind config.set. */
  configSet?: BulkChangeConfigSetInput | null | undefined;
  /** Tokens of the devices to change, at most 10000. A token that names no device in this tenant becomes a refused line. */
  deviceTokens: Array<string>;
  /** Preview. The intent for kind devices.setEnabled. */
  devicesSetEnabled?: BulkChangeDevicesSetEnabledInput | null | undefined;
  /** Preview. The intent for kind facets.set. */
  facetsSet?: BulkChangeFacetsSetInput | null | undefined;
  /** Preview. The intent for kind groups.membership. Disabled by default. Check bulkChangeReadiness before use. */
  groupsMembership?: BulkChangeGroupsMembershipInput | null | undefined;
  /** The kind of operation. config.set is covered by the compatibility policy; facets.set, devices.setEnabled and groups.membership are Preview and may change in a minor release. */
  kind: string;
  /** Name shown to people. */
  name: string;
  /** The limits to run under. */
  safety?: BulkChangeCreateSafety | null | undefined;
  /** Preview. Ordered snapshot configuration changes, in place of configSet. */
  snapshotKeys?: Array<BulkChangeConfigSetInput> | null | undefined;
  /** Preview. Frozen target for createBulkChange only. Supply an empty deviceTokens list when using a snapshot. Requires snapshot activation. */
  snapshotToken?: string | null | undefined;
  /** Preview. Optional ordered waves for the snapshot. */
  snapshotWaves?: Array<BulkChangeSnapshotWaveInput> | null | undefined;
  /** Identifier for the operation, unique within the tenant. */
  token: string;
};

/** The limits an operation asks to run under. */
export type BulkChangeCreateSafety = {
  /** Ambiguous lines that pause the operation. Omit for no limit. */
  ambiguityThreshold?: number | null | undefined;
  /** Failed lines that pause the operation. Omit for no limit. */
  failureThreshold?: number | null | undefined;
  /** The most lines applied per second. Default 10; at most 50. */
  maxPostsPerSecond?: number | null | undefined;
  /** Seconds a device has to answer before its line becomes ambiguous. Default 86400. */
  settleDeadlineSeconds?: number | null | undefined;
};

/** Preview. Enable or disable the targeted devices. */
export type BulkChangeDevicesSetEnabledInput = {
  /** Preview. True to enable each device, false to disable it. */
  enabled: boolean;
};

/** Where an operation is in dispatching its lines. A paused or dispatched operation is a resting state, not a failure. */
export type BulkChangeDispatch =
  /** Stopped for good: lines not yet applied were cancelled. */
  | 'ABORTED'
  /** Every line has been applied or refused; evidence may still be outstanding. */
  | 'DISPATCHED'
  /** Reserved for a later release. */
  | 'DRAFT'
  /** No line is applied until it is resumed. */
  | 'PAUSED'
  /** The lines are being written. */
  | 'PLANNING'
  /** Planned and waiting for a person to start it. */
  | 'READY'
  /** Lines are being applied. */
  | 'RUNNING';

/** Whether the devices have yet answered for the lines that were applied. */
export type BulkChangeEvidence =
  /** Every applied line has a verdict. */
  | 'CLOSED'
  /** At least one applied line has no verdict, or is ambiguous. */
  | 'OPEN';

/** Whether the engine that applies the operation is making progress. */
export type BulkChangeExecutorState =
  /** Running and waiting on a hold reported in the last minute; holdCode names it. */
  | 'HELD'
  /** Not running, so there is nothing to apply. */
  | 'IDLE'
  /** Running with lines left to apply, no hold, and nothing applied for five minutes. */
  | 'STALLED'
  /** Running, but no replica has reported on it in the last minute. */
  | 'UNKNOWN'
  /** Running and making progress. */
  | 'WORKING';

/** Preview. Set one declared SHARED device facet. */
export type BulkChangeFacetsSetInput = {
  /** Preview. The declared device facet key. */
  key: string;
  /** Preview. The nonblank value as text, in the declaration's type. */
  value: string;
  /** Preview. The expected type of the facet declaration. */
  valueType: string;
};

/** Preview. Add devices to or remove them from one static device group. */
export type BulkChangeGroupsMembershipInput = {
  /** Preview. ADD or REMOVE. Devices already in the requested state are skipped. */
  action: string;
  /** Preview. Token of a static device group in this tenant that is not an access scope. */
  groupToken: string;
};

/** What happened to a line when it was applied. */
export type BulkChangeLinePosting =
  /** Not applied: the operation was aborted first. */
  | 'CANCELLED'
  /** Reserved for a later release. */
  | 'DISPATCHING'
  /** Not applied yet. */
  | 'PLANNED'
  /** Applied; the device's own answer decides the settlement. */
  | 'POSTED'
  /** Reserved for a later release. */
  | 'POSTING_UNKNOWN'
  /** Not applied: the line was refused, with a code. */
  | 'REFUSED'
  /** Not applied: the target no longer qualified. */
  | 'SKIPPED';

/** Criteria for listing one operation's lines. */
export type BulkChangeLineSearchCriteria = {
  /** Only lines after this ordinal. To read every line of a running operation, ask for page 1 after the last ordinal read until a page is empty: a page number skips lines when the driver or settlement moves lines out of the filter between pages. */
  afterOrdinal?: number | null | undefined;
  /** Only lines with this code. */
  code?: string | null | undefined;
  /** 1-based page number. */
  pageNumber: number;
  /** Rows per page. */
  pageSize: number;
  /** Only lines in this posting state, one of the BulkChangeLinePosting values. Any other value is refused. */
  posting?: string | null | undefined;
  /** Only lines with this settlement, one of the BulkChangeLineSettlement values. Any other value is refused. */
  settlement?: string | null | undefined;
};

/** The device's answer for an applied line. */
export type BulkChangeLineSettlement =
  /** No answer arrived in time; a person decides. */
  | 'AMBIGUOUS'
  /** The device reported it applied the value. */
  | 'CONFIRMED'
  /** The device reported it rejected the value. */
  | 'FAILED'
  /** A person resolved an ambiguous line as confirmed. */
  | 'RESOLVED_CONFIRMED'
  /** A person resolved an ambiguous line as failed. */
  | 'RESOLVED_FAILED'
  /** The server committed a facet, device enabled-state or static group membership change. */
  | 'SERVER_APPLIED'
  /** The device was given a newer configuration before it answered for this one. */
  | 'SUPERSEDED';

/** A request to reverse a DISPATCHED or ABORTED bulk change: a new bulk change that puts back, line by line, the value each device held before. */
export type BulkChangeReversalRequest = {
  /** Name shown to people. */
  name: string;
  /** Positions of the original's lines to reverse, starting at 1. Omit to reverse every applied line. */
  ordinals?: Array<number> | null | undefined;
  /** Token of the bulk change to reverse. */
  original: string;
  /** Apply every selected line even where the value changed after the original was applied. Needs a second factor verified within five minutes. */
  overrideChanged?: boolean | null | undefined;
  /** Apply only these lines even where the value changed since. Needs a second factor verified within five minutes. */
  overrideOrdinals?: Array<number> | null | undefined;
  /** The limits to run under. */
  safety?: BulkChangeCreateSafety | null | undefined;
  /** Identifier for the reversal, unique within the tenant. Reversing again with the same token and the same request returns the first reversal. */
  token: string;
};

/** A change to the limits an operation runs under when it is resumed. Anything looser than the approved contract is refused. */
export type BulkChangeSafetyInput = {
  /** Ambiguous lines that pause the operation. At most the approved limit. */
  ambiguityThreshold?: number | null | undefined;
  /** Remove the ambiguity limit. Only where the contract has none. */
  clearAmbiguityThreshold?: boolean | null | undefined;
  /** Remove the failure limit. Only where the contract has none. */
  clearFailureThreshold?: boolean | null | undefined;
  /** Failed lines that pause the operation. At most the approved limit. */
  failureThreshold?: number | null | undefined;
  /** The most lines applied per second. At most the approved rate. */
  maxPostsPerSecond?: number | null | undefined;
};

/** Criteria for listing operations. */
export type BulkChangeSearchCriteria = {
  /** Only operations in this dispatch state, one of the BulkChangeDispatch values. Any other value is refused. */
  dispatch?: string | null | undefined;
  /** Only operations in this evidence state, one of the BulkChangeEvidence values. Any other value is refused. */
  evidence?: string | null | undefined;
  /** Only operations of this kind. */
  kind?: string | null | undefined;
  /** 1-based page number. */
  pageNumber: number;
  /** Rows per page. */
  pageSize: number;
};

/** Preview. A named subset of the frozen target selected by tokens or cumulative percentage. */
export type BulkChangeSnapshotWaveInput = {
  /** Preview. Explicit members from the snapshot. */
  deviceTokens?: Array<string> | null | undefined;
  /** Preview. Wave name. */
  name: string;
  /** Preview. Cumulative percentage of the remaining members. */
  percentage?: number | null | undefined;
};

/**
 * How an anchor uses its issuers' OCSP responders at connect. A certificate a responder says is
 * revoked is always refused (a verified revoked answer for any certificate on any verified path
 * wins); the modes differ in what an answer that could not be had means.
 */
export type CertificateOcspMode =
  /**
   * A revoked answer refuses; a status that could not be learned (a timeout, an unreachable or
   * refused responder, an unusable answer) is ADMITTED and counted. Availability over completeness.
   */
  | 'ENFORCE_KNOWN'
  /** No responder is asked. The default for every anchor. */
  | 'OFF'
  /**
   * A revoked answer refuses, and so does a certificate whose status could not be confirmed
   * current. A responder outage refuses new connects once cached answers expire.
   */
  | 'REQUIRE_CURRENT';

/** How an anchor treats the completeness of its revocation lists. */
export type CertificateRevocationMode =
  /** A listed certificate is refused; an issuer with no list, or a stale one, is allowed. */
  | 'ENTRIES'
  /** A listed certificate is refused, and so is one whose issuer has no current list. */
  | 'REQUIRE_CURRENT';

/** Fields for a new command definition. */
export type CommandDefinitionCreateRequest = {
  /**
   * The key used to send the command. Letters, digits, hyphens and underscores, starting
   * with a letter or digit; at most 128 characters. Dots may separate namespaced segments
   * (for example sparkplug.write): each segment follows the same rule, and a leading,
   * trailing or doubled dot is refused. A key the profile already declares is refused
   * with CONFLICT.
   */
  commandKey: string;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Token of the profile to declare the command on. An unknown token fails the request. */
  deviceProfileToken: string;
  /** Optional declarative LoRaWAN payload encoder JSON. Null keeps the raw payload contract. */
  encoder?: string | null | undefined;
  /**
   * How disruptive the command is: NORMAL (the default), DISRUPTIVE or DESTRUCTIVE.
   * DISRUPTIVE and DESTRUCTIVE commands wait for the device type's maintenance window. An
   * unknown value fails the request.
   */
  impact?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * The command's parameters: a JSON array of descriptors, each with a name and optional
   * description, kind (SCALAR, the default, or OBJECT with nested parameters), dataType
   * (DOUBLE, INT, BOOLEAN or STRING), unit, required, default, minValue, maxValue and enum.
   * Unknown keys and inconsistent constraints are refused. Omit it for a command without
   * structured arguments.
   */
  parameterSchema?: string | null | undefined;
  /** Identifier for the new command definition. A token already in use in the tenant is refused with CONFLICT. */
  token: string;
};

/** Criteria for searching command definitions. Results are newest first. */
export type CommandDefinitionSearchCriteria = {
  /** Return only definitions with exactly this command key. */
  commandKey?: string | null | undefined;
  /** Return only definitions on the profile with this token. An unknown token matches nothing. */
  deviceProfile?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update to a command definition. Omit a field to leave the stored value alone,
 * send a value to set it, or send an explicit null to clear it; the fields that cannot be
 * cleared say so. The definition is named by the mutation's token argument, so there is no
 * token here. Any refusal leaves the definition unchanged.
 */
export type CommandDefinitionUpdateRequest = {
  /**
   * New command key, in the same format as on create. An explicit null or a blank value is
   * refused, and a key already declared on the profile is refused with CONFLICT.
   */
  commandKey?: string | null | undefined;
  /** New description, or null to clear it. */
  description?: string | null | undefined;
  /**
   * Token of another profile to move the definition to. An explicit null or a blank value is
   * refused, and an unknown token fails the whole update. The command key must be unique in the profile the
   * definition ends up in.
   */
  deviceProfileToken?: string | null | undefined;
  /** Optional declarative LoRaWAN payload encoder JSON. Null keeps the raw payload contract. */
  encoder?: string | null | undefined;
  /**
   * New impact (NORMAL, DISRUPTIVE or DESTRUCTIVE). An explicit null or an unknown value is
   * refused. The change reaches devices when the profile is published.
   */
  impact?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
  /**
   * New parameters (validated as on create), or null to make the command one without
   * structured arguments.
   */
  parameterSchema?: string | null | undefined;
};

/**
 * One key of a configuration declaration. The key must follow the attribute-key grammar
 * (letters, digits, hyphens and underscores, starting with a letter or digit), be unique
 * within the declaration, and carry a valid value type.
 */
export type ConfigurationKeyInput = {
  /** An optional human-readable note. */
  description?: string | null | undefined;
  /** The shared attribute key. */
  key: string;
  /** How the key's value is typed: STRING, LONG, DOUBLE, BOOLEAN or JSON. */
  valueType: string;
};

/** Data required to create a customer. */
export type CustomerCreateRequest = {
  /** Token of the customer type to create it under. An unknown token is refused. */
  customerTypeToken: string;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /** Identifier for the new customer, unique within the tenant. Cannot be changed later. */
  token: string;
};

/** Criteria for listing customers. */
export type CustomerSearchCriteria = {
  /** Only customers of the customer type with this token. Omit for every customer. */
  customerTypeToken?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/** Data required to create a customer type. */
export type CustomerTypeCreateRequest = {
  /** Background colour to display the customer type with, up to 32 characters. Not validated. */
  backgroundColor?: string | null | undefined;
  /** Border colour to display the customer type with, up to 32 characters. Not validated. */
  borderColor?: string | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Foreground (text) colour to display the customer type with, up to 32 characters. Not validated. */
  foregroundColor?: string | null | undefined;
  /**
   * Name of an icon representing the customer type, up to 128 characters. Not checked against any
   * icon set.
   */
  icon?: string | null | undefined;
  /** URL of an image representing the customer type, up to 512 characters. */
  imageUrl?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * The classes an entity of this type is, as CURIEs (for example sdm-streetlighting:Streetlight)
   * or full IRIs inside an enabled vocabulary. Each must be a CLASS of a pack the tenant has
   * enabled, or a term under a custom prefix it declared; at most 8. A term outside the
   * enabled vocabularies, of the wrong kind, deprecated, or malformed fails the request with
   * INVALID_ARGUMENT naming it. Stored as expanded IRIs. Omit for none.
   */
  semanticTypes?: Array<string> | null | undefined;
  /** Identifier for the new customer type, unique within the tenant. Cannot be changed later. */
  token: string;
};

/** Criteria for listing customer types. */
export type CustomerTypeSearchCriteria = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update of a customer type. Each field has three states: omit it to keep the stored value,
 * send null to clear it, or send a value to set it. There is no token field: the mutation's token
 * argument names the record, so a token cannot be moved.
 */
export type CustomerTypeUpdateRequest = {
  /** Background colour; null clears it. */
  backgroundColor?: string | null | undefined;
  /** Border colour; null clears it. */
  borderColor?: string | null | undefined;
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /** Foreground colour; null clears it. */
  foregroundColor?: string | null | undefined;
  /** Icon name; null clears it. */
  icon?: string | null | undefined;
  /** Image URL; null clears it. */
  imageUrl?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
  /**
   * New classes, replacing the stored ones: null or an empty list clears them. Omit to leave
   * them alone. Validated as on create; only a request that names this field is validated.
   */
  semanticTypes?: Array<string> | null | undefined;
};

/**
 * A partial update of a customer. Each field has three states: omit it to keep the stored value, send
 * null to clear it, or send a value to set it. There is no token field: the mutation's token argument
 * names the record, so a token cannot be moved.
 */
export type CustomerUpdateRequest = {
  /**
   * Re-points the customer at a different customer type. Omit to keep the current one. Null is
   * refused, because every customer must reference a type, and so is an unknown token; a refusal
   * writes nothing.
   */
  customerTypeToken?: string | null | undefined;
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
};

/**
 * Data required to create a detection rule on a device profile. The definition is checked to be well-
 * formed JSON on write; the detection engine does the authoritative validation when the profile is
 * published.
 */
export type DetectionRuleCreateRequest = {
  /** Door used for this save; omitted or null means API. Adds to the recorded set and never erases earlier doors, including DESCRIBE. */
  authoredVia?: AuthoredVia | null | undefined;
  /**
   * The visual automation canvas document the rule was authored with. Omit for a rule authored as a
   * form. When present it must be a JSON object; it is stored verbatim and not interpreted.
   */
  authoringGraph?: string | null | undefined;
  /** The rule as a JSON document in the detection engine's rule language. Must be well-formed JSON. */
  definition: string;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Token of the device profile to declare the rule on. An unknown token is refused. */
  deviceProfileToken: string;
  /** Whether the rule is live. A disabled rule is kept but not run. */
  enabled: boolean;
  /**
   * Token of a dynamic entity group to scope the rule to. Omit both scope fields for a rule that
   * covers every device of the profile, or set both together. Checked on save: it must name a
   * published dynamic group version.
   */
  entityGroupToken?: string | null | undefined;
  /** Published version of the entity group to scope the rule to. Set together with entityGroupToken. */
  entityGroupVersion?: number | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /** Identifier for the new rule, unique within the tenant. Cannot be changed later. */
  token: string;
};

/** Criteria for listing detection rules. */
export type DetectionRuleSearchCriteria = {
  /** Only rules declared on the device profile with this token. Omit for every rule. */
  deviceProfile?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update of a detection rule. Each field has three states: omit it to keep the stored value,
 * send null to clear it, or send a value to set it. The rule's token is not here because the
 * mutation's token argument names the rule and an update cannot move it. The authoredVia field
 * records this save's door instead: omitted or null means API, and previous doors are retained.
 */
export type DetectionRuleUpdateRequest = {
  /** Door used for this save; omitted or null means API. Adds to the recorded set and never erases earlier doors, including DESCRIBE. */
  authoredVia?: AuthoredVia | null | undefined;
  /**
   * The visual canvas document. Null drops it, which is what a form edit of a canvas-authored rule
   * needs since the graph is then stale; omitting it keeps it.
   */
  authoringGraph?: string | null | undefined;
  /**
   * The rule JSON document. Required: null is refused, because a rule with no definition detects
   * nothing.
   */
  definition?: string | null | undefined;
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /**
   * Moves the rule to this device profile. Null is refused, and an unknown token refuses the whole
   * update.
   */
  deviceProfileToken?: string | null | undefined;
  /**
   * Whether the rule is live. Null is refused rather than read as false, which would silently park a
   * live rule.
   */
  enabled?: boolean | null | undefined;
  /**
   * Entity group scope. The two scope fields are applied independently and then checked as a pair
   * against what the rule ends up with, so naming one without the other is refused. Null on either
   * removes the scope.
   */
  entityGroupToken?: string | null | undefined;
  /** Published version of the scoping entity group. See entityGroupToken for how the pair is applied. */
  entityGroupVersion?: number | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
};

/**
 * A name for a device in a sender's vocabulary. The value is checked against the scheme and
 * stored in one canonical spelling, so the same DevEUI written in either case is one alias.
 */
export type DeviceAliasInput = {
  /** lorawan.deveui, tts.device-id, or custom.<name> (lower-case letters, digits, hyphen and underscore, up to 63 characters). */
  scheme: string;
  /**
   * lorawan.deveui: exactly 16 hexadecimal digits. tts.device-id: 1 to 36 letters, digits and
   * hyphens. custom.<name>: 1 to 128 characters with no control characters, case kept.
   */
  value: string;
};

/**
 * Creates many devices of one type from templates. Device n of the batch (n running from
 * startIndex to startIndex + count - 1) is rendered by replacing {n} with n, or {n:0Wd}
 * with n zero-padded to width W. Each template may be at most 256 characters, with a pad
 * width of at most 128. The whole batch is created or none of it is.
 */
export type DeviceBulkCreateRequest = {
  /** Number of devices to create, from 1 to 1000. */
  count: number;
  /** Token of the device type for every device. An unknown token fails the request. */
  deviceTypeToken: string;
  /**
   * Template for the external ids. Optional. {random} renders a fresh random value per
   * device. When creating more than one device the template must contain {n}, {n:0Wd} or
   * {random}, since external ids are unique within the tenant. A rendered value may be at
   * most 256 characters.
   */
  externalIdTemplate?: string | null | undefined;
  /** Metadata given to every device. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Template for the device names. Optional; {random} is not allowed. A rendered name may be at most 128 characters. */
  nameTemplate?: string | null | undefined;
  /** Index of the first device. Defaults to 1; values below 1 are refused. */
  startIndex?: number | null | undefined;
  /**
   * Template for the device tokens. It must contain {n} or {n:0Wd} so each token is
   * distinct, must not contain {random}, and every rendered token must be a valid token
   * not already in use.
   */
  tokenTemplate: string;
};

/** Fields for a new device. */
export type DeviceCreateRequest = {
  /**
   * Names a sender other than the platform knows the device by, such as its LoRaWAN DevEUI. At
   * most 8, one per scheme. A value another device in the tenant already holds under the scheme
   * is refused with CONFLICT. Omitted or null creates the device with none.
   */
  aliases?: Array<DeviceAliasInput> | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Token of the device's type. An unknown token fails the request. */
  deviceTypeToken: string;
  /** False to create the device already disabled. Omitted or null creates it enabled. */
  enabled?: boolean | null | undefined;
  /**
   * Optional business identifier, up to 256 characters. A value another device in the
   * tenant already has is refused with CONFLICT.
   */
  externalId?: string | null | undefined;
  /**
   * Token of the gateway device to create this device behind. The same rules as
   * assignDeviceGateway apply, and a refusal fails the create. Omitted or null creates the
   * device behind no gateway.
   */
  gatewayToken?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * Token of a provisioning profile to EARMARK the device for. Only that profile may later
   * adopt this device when it registers itself; the profile must exist in the tenant and be of
   * this device's type, otherwise the request is refused with INVALID_VALUE. Omitted or null
   * earmarks nothing, and no profile will take the device over.
   */
  provisioningProfileToken?: string | null | undefined;
  /** Identifier for the new device. A token already in use in the tenant is refused with CONFLICT. */
  token: string;
};

/** Data required to create a device credential. */
export type DeviceCredentialCreateRequest = {
  /**
   * X509_CERTIFICATE only: the device certificate in PEM, optionally followed by the
   * intermediates that link it to the trust anchor. The chain is verified when the credential
   * is created, so one that could not authenticate is refused with INVALID_VALUE. Only the
   * device certificate is stored. Requires trustAnchorToken. Refused for any other type.
   */
  certificatePem?: string | null | undefined;
  /**
   * The MQTT username, or the access token for ACCESS_TOKEN (at most 256 bytes). The token
   * is stored only as a keyed digest and is returned once, in this mutation's response.
   */
  credentialId: string;
  /** The kind of credential: ACCESS_TOKEN, MQTT_BASIC or X509_CERTIFICATE. Any other value is refused. */
  credentialType: string;
  /**
   * The password for an MQTT_BASIC credential: at least 16 bytes, counted as sent, and at
   * most 4096. A shorter one is refused with extensions.code INVALID_VALUE. Write-only; it
   * is stored only as a keyed digest. A password set before the 16-byte minimum keeps
   * working until it is next changed.
   */
  credentialValue?: string | null | undefined;
  /** Token of the device the credential authenticates. An unknown token is refused. */
  deviceToken: string;
  /** Whether the credential can authenticate. A disabled credential is kept but refused at connect. */
  enabled: boolean;
  /** When the credential stops authenticating, as an RFC 3339 timestamp. Omit for never. */
  expiresAt?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Identifier for the new credential record, unique within the tenant. */
  token: string;
  /** X509_CERTIFICATE only: the trust anchor the certificate's chain must reach, at creation and at every connect. */
  trustAnchorToken?: string | null | undefined;
};

/** Criteria for listing device credentials. Every facet is optional and they AND together. */
export type DeviceCredentialSearchCriteria = {
  /**
   * An MQTT username, or for ACCESS_TOKEN either the access token or the fingerprint a read
   * returns. The token is matched through its digest; it is never stored or compared as sent.
   */
  credentialId?: string | null | undefined;
  /** Only credentials of this type: ACCESS_TOKEN, MQTT_BASIC or X509_CERTIFICATE. */
  credentialType?: string | null | undefined;
  /** Only credentials of the device with this token. */
  device?: string | null | undefined;
  /** True selects enabled credentials and false disabled ones. Omit for either. */
  enabled?: boolean | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update of a device credential. Each field has three states: omit it to keep the stored
 * value, send null to clear it, or send a value to set it. The token is not here because the
 * mutation's token argument names the credential and an update cannot move it.
 */
export type DeviceCredentialUpdateRequest = {
  /**
   * The MQTT username, or the new access token for ACCESS_TOKEN. Setting it on an
   * ACCESS_TOKEN credential rotates the token: the old one stops working at once and the
   * new one is returned once, in this mutation's response. Required when this request
   * changes the credential's type to or from ACCESS_TOKEN, and refused otherwise with
   * extensions.code INVALID_VALUE.
   */
  credentialId?: string | null | undefined;
  /** The kind of credential. Required: null is refused. Validated against the known types when sent. */
  credentialType?: string | null | undefined;
  /**
   * The new password for an MQTT_BASIC credential: at least 16 bytes, counted as sent, and at
   * most 4096. A shorter one is refused with extensions.code INVALID_VALUE. Required when this
   * request changes the credential's type to MQTT_BASIC. Ignored for a type that has no
   * password. Write-only; it is stored only as a keyed digest. A password set before the 16-byte minimum keeps
   * working until it is next changed.
   */
  credentialValue?: string | null | undefined;
  /**
   * Re-points the credential at another device. Null is refused, and an unknown token refuses the
   * whole update.
   */
  deviceToken?: string | null | undefined;
  /**
   * Whether the credential can authenticate. Null is refused rather than read as false, which would
   * silently disable the credential and take the device offline at its next reconnect.
   */
  enabled?: boolean | null | undefined;
  /**
   * When the credential stops authenticating, as an RFC 3339 timestamp. Null, or an empty string
   * such as a cleared form field sends, means never expires.
   */
  expiresAt?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
};

/** Operator snapshot for one device. Supply at least one identifier. Omitted fields are cleared. */
export type DeviceEsimSeedRequest = {
  /** Active profile label, up to 128 characters. */
  activeProfile?: string | null | undefined;
  /** Connectivity provider label, up to 128 characters. */
  connectivityProvider?: string | null | undefined;
  /** Token of the device in this tenant. */
  deviceToken: string;
  /** The 32-digit eUICC identifier, including check digits. */
  eid?: string | null | undefined;
  /** The active profile identifier, including its check digit. */
  iccid?: string | null | undefined;
};

/** A free-text classification field whose values in use facetValues can list. */
export type DeviceFacet =
  /** The category field of device profiles. */
  | 'CATEGORY'
  /** The manufacturer field of device types. */
  | 'MANUFACTURER'
  /** The model field of device types. */
  | 'MODEL';

/** How an import treats credentials. No mode generates a secret. */
export type DeviceImportMode =
  /**
   * Create each device together with the credential a factory supplied for it, in one
   * transaction. credentialType and credentialId are required on every row.
   */
  | 'FACTORY_CREDENTIALS'
  /** Create devices only. Credential columns are refused. */
  | 'NONE';

/** What happened to one row of an import. */
export type DeviceImportOutcome =
  /** The device, external id or credential id is taken by something different. Nothing was written. */
  | 'CONFLICT'
  /** The device (and its credential, in FACTORY_CREDENTIALS mode) was created; on a dry run, would be. */
  | 'CREATED'
  /** The device already exists exactly as the row describes it. A success; nothing was written. */
  | 'EXISTS'
  /** The row is malformed or names something that does not exist. */
  | 'INVALID'
  /** The row is well-formed and was refused by a rule of the platform. */
  | 'REFUSED';

/** One device of an import file. */
export type DeviceImportRow = {
  /**
   * Names a sender other than the platform knows the device by, as on a single create. A value
   * another device holds makes the row a CONFLICT and a malformed one makes it INVALID. A device
   * that already exists with a different alias set makes the row a CONFLICT.
   */
  aliases?: Array<DeviceAliasInput> | null | undefined;
  /** The id the device presents (the access token itself, or the MQTT username). FACTORY_CREDENTIALS mode only. */
  credentialId?: string | null | undefined;
  /** ACCESS_TOKEN or MQTT_BASIC. FACTORY_CREDENTIALS mode only. */
  credentialType?: string | null | undefined;
  /**
   * The MQTT_BASIC password, at least 16 bytes. Write-only: stored as a keyed digest, never
   * returned, logged or compared on a re-run. FACTORY_CREDENTIALS mode only.
   */
  credentialValue?: string | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Token of the device's type. An unknown token makes the row INVALID. */
  deviceTypeToken: string;
  /** Optional business identifier, up to 256 characters. Checked for conflicts; never the key. */
  externalId?: string | null | undefined;
  /**
   * Horizontal accuracy in metres, not negative. Needs installedLatitude and installedLongitude.
   * Like installedElevation, an omitted accuracy compares as none against a device that exists.
   */
  installedAccuracy?: number | null | undefined;
  /**
   * Metres above the WGS84 ellipsoid. Needs installedLatitude and installedLongitude. When a
   * device that already exists is compared, an omitted elevation compares as NONE: a row that
   * leaves it out, against a device whose stored position has one, is a CONFLICT.
   */
  installedElevation?: number | null | undefined;
  /**
   * Degrees north where the device was installed, for a device that is fixed in place. Given
   * together with installedLongitude or not at all. A value outside -90 to 90 makes the row
   * INVALID. The position is stored with source IMPORT. A device that already exists makes the
   * row a CONFLICT when its stored position differs, and always for a caller without
   * location:installed:read, which is never told whether the position matches.
   */
  installedLatitude?: number | null | undefined;
  /** Degrees east where the device was installed, -180 to 180. See installedLatitude. */
  installedLongitude?: number | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * Token of a provisioning profile to earmark the device for. An unknown profile, or one of a
   * different device type, makes the row INVALID. A device that already exists with a different
   * earmark makes the row a CONFLICT.
   */
  provisioningProfileToken?: string | null | undefined;
  /** Identifier of the device, and the key a re-run matches on. Required. */
  token: string;
};

/**
 * Sets a profile's position declaration. Supplying it states that the devices report their
 * own position; an empty object makes that statement with no expectations.
 */
export type DeviceLocationDeclarationInput = {
  /**
   * Horizontal accuracy to expect, in metres. Must be a positive finite number when sent;
   * omit it or send null to state no expectation.
   */
  expectedAccuracyMeters?: number | null | undefined;
  /**
   * How often a position fix is expected, in seconds. Must be positive when sent; omit it
   * or send null to state no expectation.
   */
  expectedUpdateIntervalSeconds?: number | null | undefined;
};

/** Fields for a new device profile. Its definitions are added afterwards, and take effect when the profile is published. */
export type DeviceProfileCreateRequest = {
  /** Functional class of the devices, such as thermostat or meter, up to 64 characters. */
  category?: string | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /**
   * Whether the devices report their own position, and what to expect of it. Omit it when
   * they do not.
   */
  location?: DeviceLocationDeclarationInput | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /** Identifier for the new profile. A token already in use in the tenant is refused with CONFLICT. */
  token: string;
};

/** Criteria for searching device profiles. Results are newest first. */
export type DeviceProfileSearchCriteria = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update to a device profile's own fields. Omit a field to leave the stored value
 * alone, send a value to set it, or send an explicit null to clear it. The profile is named
 * by the mutation's token argument; use renameDeviceProfile to change its token. Changes
 * here are part of the draft.
 */
export type DeviceProfileUpdateRequest = {
  /** New category, or null to clear it. */
  category?: string | null | undefined;
  /** New description, or null to clear it. */
  description?: string | null | undefined;
  /**
   * New position declaration, replacing the stored one; null states that the devices do
   * not report their own position. An empty object states that they do, with no
   * expectations.
   */
  location?: DeviceLocationDeclarationInput | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
};

/**
 * What a caller sends to swap the physical unit behind a device identity. It carries no device
 * identity fields on purpose: there is no token, external id, device type or name, so a replacement
 * cannot move the identity, the business key or the profile binding. Rotate credentials, not identity.
 */
export type DeviceReplaceRequest = {
  /**
   * The identifier the new unit presents at connect time. Optional only for ACCESS_TOKEN, where a
   * random token is minted and returned once in newCredential; required for every other type, since
   * the server cannot invent an MQTT username.
   */
  credentialId?: string | null | undefined;
  /** Token for the new credential record. A UUID is generated when omitted. */
  credentialToken?: string | null | undefined;
  /** Type of the credential minted for the incoming unit. Defaults to ACCESS_TOKEN. */
  credentialType?: string | null | undefined;
  /**
   * The password for an MQTT_BASIC credential: at least 16 bytes, counted as sent, and at
   * most 4096. A shorter one is refused with extensions.code INVALID_VALUE. Write-only; it
   * is stored only as a keyed digest. A password set before the 16-byte minimum keeps
   * working until it is next changed.
   */
  credentialValue?: string | null | undefined;
  /** Token of the surviving logical device. An unknown token is refused. */
  deviceToken: string;
  /** When the new credential stops authenticating, as an RFC 3339 timestamp. Omit for never. */
  expiresAt?: string | null | undefined;
  /**
   * The operator's free-text note, for example water ingress or an RMA number. Recorded on the
   * replacement.
   */
  reason?: string | null | undefined;
  /**
   * The incoming physical unit's own identifier, such as a manufacturer serial or IMEI. Recorded on
   * the replacement, not on the device.
   */
  unitIdentifier?: string | null | undefined;
};

/** Criteria for listing device replacement records. */
export type DeviceReplacementSearchCriteria = {
  /** Only the replacements of the device with this token. Omit for every device. */
  device?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/** Criteria for searching devices. Results are newest first. */
export type DeviceSearchCriteria = {
  /**
   * Return only the device this alias names. The value is matched in its stored spelling, so
   * a DevEUI in either case finds the same device. A malformed alias is refused with
   * INVALID_VALUE, and a caller limited to part of the tenant is refused.
   */
  alias?: DeviceAliasInput | null | undefined;
  /** Return only devices of the device type with this token. An unknown token matches nothing. */
  deviceType?: string | null | undefined;
  /** Match a full eUICC identifier of 32 digits. Requires device:esim:identifiers:read. */
  eid?: string | null | undefined;
  /** Match the observed connectivity provider label exactly. */
  esimProvider?: string | null | undefined;
  /**
   * Return only devices earmarked for the provisioning profile with this token. An unknown
   * token matches nothing.
   */
  expectedProvisioningProfile?: string | null | undefined;
  /** Filter by whether eSIM inventory has been recorded. */
  hasEsim?: boolean | null | undefined;
  /** Match a full active profile identifier of 18 to 20 digits. Requires device:esim:identifiers:read. */
  iccid?: string | null | undefined;
  /**
   * Return only devices whose name or token contains this text, ignoring case (a name is
   * optional, so an unnamed device is found by its token). Blank matches all.
   */
  nameContains?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
  /**
   * Return only devices that hold a credential issued by the provisioning profile with this
   * token, revoked ones included. An unknown token matches nothing.
   */
  provisioningProfile?: string | null | undefined;
};

/** Data required to create a trust anchor. */
export type DeviceTrustAnchorCreateRequest = {
  /**
   * Exactly one CA certificate in PEM: it must be a CA that may sign certificates, unexpired,
   * use an RSA (2048 to 8192 bits), P-256, P-384 or Ed25519 key, be signed with a modern hash,
   * and carry no name constraints. A private key anywhere in the text is refused. A tenant may
   * hold 32 anchors.
   */
  certificatePem: string;
  /** Free-text description. */
  description?: string | null | undefined;
  /** Defaults to true. */
  enabled?: boolean | null | undefined;
  /** Free-form JSON the platform stores and does not interpret. */
  metadata?: string | null | undefined;
  /** Human-readable name. */
  name?: string | null | undefined;
  /** Identifier of the anchor, unique within the tenant. */
  token: string;
};

/** Criteria used when searching for trust anchors. */
export type DeviceTrustAnchorSearchCriteria = {
  /** Only anchors that are (or are not) enabled. */
  enabled?: boolean | null | undefined;
  /** 1-based page number. */
  pageNumber: number;
  /** Anchors per page. */
  pageSize: number;
};

/**
 * A PARTIAL update: omit a field to leave it, send null to clear a nullable one. The
 * certificate cannot be changed (another CA is another anchor).
 */
export type DeviceTrustAnchorUpdateRequest = {
  /** Free-text description. Null clears it. */
  description?: string | null | undefined;
  /**
   * Required and unclearable. Setting it false ends the live sessions of the devices that rely
   * on the anchor; if that cannot be confirmed the change is saved and the call answers that the
   * sessions were not confirmed ended, and repeating it asks again.
   */
  enabled?: boolean | null | undefined;
  /** Free-form JSON the platform stores and does not interpret. Null clears it. */
  metadata?: string | null | undefined;
  /** Human-readable name. Null clears it. */
  name?: string | null | undefined;
  /**
   * Required and unclearable. OFF asks no responder. ENFORCE_KNOWN and REQUIRE_CURRENT are refused
   * while the instance's OCSP switch is off; REQUIRE_CURRENT is refused unless the instance allows
   * it, and needs ocspResponderUrl.
   */
  ocspMode?: CertificateOcspMode | null | undefined;
  /**
   * An http or https URL, without credentials, that replaces each certificate's own responder.
   * Null clears it. The address it resolves to must be one the instance's egress policy allows.
   */
  ocspResponderUrl?: string | null | undefined;
  /**
   * Required and unclearable. Switching to REQUIRE_CURRENT is refused while the anchor holds no
   * current revocation list, or a registered certificate under it was issued by a CA that has none:
   * the switch would refuse every such device.
   */
  revocationMode?: CertificateRevocationMode | null | undefined;
  /**
   * A Go duration of whole seconds, 0s to 168h. Null restores the instance default. While the
   * anchor is in REQUIRE_CURRENT, a change is refused if it would leave an issuer without a current
   * list.
   */
  revocationStaleGrace?: string | null | undefined;
};

/** Fields for a new device type. */
export type DeviceTypeCreateRequest = {
  /** Background colour, up to 32 characters. */
  backgroundColor?: string | null | undefined;
  /** Border colour, up to 32 characters. */
  borderColor?: string | null | undefined;
  /**
   * Command channel of the type: PUBLISH or HTTP_PULL, or omit it (or send an empty value) for
   * the default channel, which behaves as PUBLISH. Any other value fails the request with
   * INVALID_VALUE.
   */
  commandChannel?: string | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Foreground (text) colour, up to 32 characters. */
  foregroundColor?: string | null | undefined;
  /** Name of an icon representing the device type, up to 128 characters. */
  icon?: string | null | undefined;
  /** URL of an image representing the device type, up to 512 characters. */
  imageUrl?: string | null | undefined;
  /**
   * Token of the maintenance window that holds the type's disruptive commands until it
   * opens. Omit it, or send an empty value, for a type with no window. An unknown token
   * fails the request.
   */
  maintenanceWindowToken?: string | null | undefined;
  /** Manufacturer of the devices of this type, up to 128 characters. */
  manufacturer?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Model of the devices of this type, up to 128 characters. */
  model?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * Token of the device profile the type adopts. Omit it, or send an empty value, for a
   * type with no profile. An unknown token fails the request.
   */
  profileToken?: string | null | undefined;
  /**
   * The classes an entity of this type is, as CURIEs (for example sdm-streetlighting:Streetlight)
   * or full IRIs inside an enabled vocabulary. Each must be a CLASS of a pack the tenant has
   * enabled, or a term under a custom prefix it declared; at most 8. A term outside the
   * enabled vocabularies, of the wrong kind, deprecated, or malformed fails the request with
   * INVALID_ARGUMENT naming it. Stored as expanded IRIs. Omit for none.
   */
  semanticTypes?: Array<string> | null | undefined;
  /** Identifier for the new device type. A token already in use in the tenant is refused with CONFLICT. */
  token: string;
};

/** Criteria for searching device types. Results are newest first. */
export type DeviceTypeSearchCriteria = {
  /**
   * Return only device types whose name or token contains this text, ignoring case (a name is
   * optional, so an unnamed type is found by its token). Blank matches all.
   */
  nameContains?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update to a device type. Omit a field to leave the stored value alone, send a
 * value to set it, or send an explicit null to clear it; sending only name renames the type
 * and changes nothing else. The type is named by the mutation's token argument, so there is
 * no token here and a type's token cannot be changed.
 */
export type DeviceTypeUpdateRequest = {
  /** New background colour, or null to clear it. */
  backgroundColor?: string | null | undefined;
  /** New border colour, or null to clear it. */
  borderColor?: string | null | undefined;
  /**
   * New command channel: PUBLISH or HTTP_PULL, or null (or an empty value) to return the type
   * to the default channel, which behaves as PUBLISH. Any other value fails the whole update
   * with INVALID_VALUE.
   */
  commandChannel?: string | null | undefined;
  /** New description, or null to clear it. */
  description?: string | null | undefined;
  /** New foreground colour, or null to clear it. */
  foregroundColor?: string | null | undefined;
  /** New icon name, or null to clear it. */
  icon?: string | null | undefined;
  /** New image URL, or null to clear it. */
  imageUrl?: string | null | undefined;
  /**
   * Token of the maintenance window the type should use; null or an empty value removes the
   * current one, after which its disruptive commands are sent whenever the device is
   * reachable. An unknown token fails the whole update. Commands already waiting for the old
   * window are moved to the new schedule within about a minute.
   */
  maintenanceWindowToken?: string | null | undefined;
  /** New manufacturer, or null to clear it. */
  manufacturer?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** New model, or null to clear it. */
  model?: string | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
  /**
   * Token of the profile the type should adopt; null or an empty value detaches the
   * current profile. An unknown token fails the whole update. Changing the profile changes
   * what every device of the type measures and accepts.
   */
  profileToken?: string | null | undefined;
  /**
   * New classes, replacing the stored ones: null or an empty list clears them. Omit to leave
   * them alone. Validated as on create; only a request that names this field is validated.
   */
  semanticTypes?: Array<string> | null | undefined;
};

/**
 * A partial update to a device. Omit a field to leave the stored value alone, send a value
 * to set it, or send an explicit null to clear it; the fields that cannot be cleared say so.
 * The device is named by the mutation's token argument, so there is no token here. An empty
 * object changes nothing.
 */
export type DeviceUpdateRequest = {
  /**
   * Replaces the device's aliases with exactly this list. Null or an empty list removes them
   * all; omit the field to leave them alone. A value another device already holds under a
   * scheme refuses the whole update with CONFLICT.
   */
  aliases?: Array<DeviceAliasInput> | null | undefined;
  /** New description, or null to clear it. */
  description?: string | null | undefined;
  /**
   * Token of a different device type to move the device to. An explicit null or an empty
   * value is refused, because every device must have a type; an unknown token fails the
   * whole update.
   */
  deviceTypeToken?: string | null | undefined;
  /**
   * False to disable the device, true to enable it again. An explicit null is refused.
   * Disabling a device that is already disabled keeps the time it was first disabled.
   */
  enabled?: boolean | null | undefined;
  /** New business identifier, or null to clear it. A value another device already has is refused with CONFLICT. */
  externalId?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
};

/** Origin of an eSIM inventory observation. */
export type EsimInventorySource =
  /** Inventory observed by the device. */
  | 'DEVICE_REPORT'
  /** Inventory seeded by an operator. */
  | 'OPERATOR_SEED';

/** Criteria for listing entity attributes. Every facet is optional and they AND together. */
export type EntityAttributeSearchCriteria = {
  /** Only attributes whose key is one of these, at most 1000 keys. */
  attrKeys?: Array<string> | null | undefined;
  /**
   * Only attributes of the entity with this token. It takes effect only together with entityType; an
   * entity that does not exist finds nothing.
   */
  entity?: string | null | undefined;
  /** Only attributes of entities of this type, for example device. */
  entityType?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
  /** Only attributes in this scope: CLIENT, SERVER or SHARED. */
  scope?: string | null | undefined;
};

/**
 * Data required to set, or replace, an entity attribute. The owner is resolved from its type and
 * token, which must name an existing entity.
 */
export type EntityAttributeSetRequest = {
  /** The attribute's key, up to 128 bytes. */
  attrKey: string;
  /** Token of the entity the attribute belongs to. */
  entity: string;
  /** Entity type of the owner, for example device. */
  entityType: string;
  /** CLIENT, SERVER or SHARED. See EntityAttribute.scope. Any other value is refused. */
  scope: string;
  /** The attribute's value as text, up to 64 KiB. Omit or send null for none. */
  value?: string | null | undefined;
  /** How to read value: STRING, LONG, DOUBLE, BOOLEAN or JSON. Any other value is refused. */
  valueType: string;
};

/**
 * Data required to create an entity group. membershipMode defaults to static; a selector is required
 * for a dynamic group and refused for a static one. Edit a group afterwards with
 * EntityGroupUpdateRequest.
 */
export type EntityGroupCreateRequest = {
  /** Background colour to display the group with, up to 32 characters. Not validated. */
  backgroundColor?: string | null | undefined;
  /** Border colour to display the group with, up to 32 characters. Not validated. */
  borderColor?: string | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Foreground (text) colour to display the group with, up to 32 characters. Not validated. */
  foregroundColor?: string | null | undefined;
  /** Name of an icon representing the group, up to 128 characters. Not checked against any icon set. */
  icon?: string | null | undefined;
  /** URL of an image representing the group, up to 512 characters. */
  imageUrl?: string | null | undefined;
  /** The entity family the group collects: device, asset, area or customer. Cannot be changed later. */
  memberType: string;
  /** static or dynamic. Omitted means static. Cannot be changed later. */
  membershipMode?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * The CEL membership selector. Required, and only allowed, when membershipMode is dynamic. It is
   * compiled and cost-checked on create.
   */
  selector?: string | null | undefined;
  /** Identifier for the new group, unique within the tenant. Cannot be changed later. */
  token: string;
};

/** Criteria for listing entity groups. memberType and membershipMode are optional filters. */
export type EntityGroupSearchCriteria = {
  /** Keep only the groups that are (true) or are not (false) access scopes. Omit it for both. */
  accessScope?: boolean | null | undefined;
  /** Only groups collecting this entity family: device, asset, area or customer. */
  memberType?: string | null | undefined;
  /** Only groups with this membership mode: static or dynamic. */
  membershipMode?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update of an entity group. Each field has three states: omit it to keep the stored value,
 * send null to clear it, or send a value to set it. The token, memberType and membershipMode are
 * absent because they are identity: changing the family would leave members that do not belong, and
 * converting between static and dynamic would orphan the members.
 */
export type EntityGroupUpdateRequest = {
  /** Background colour; null clears it. */
  backgroundColor?: string | null | undefined;
  /** Border colour; null clears it. */
  borderColor?: string | null | undefined;
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /** Foreground colour; null clears it. */
  foregroundColor?: string | null | undefined;
  /** Icon name; null clears it. */
  icon?: string | null | undefined;
  /** Image URL; null clears it. */
  imageUrl?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
  /**
   * The membership selector of a dynamic group; refused for a static group. A provided selector is
   * recompiled and cost-checked before it replaces the stored draft. Null is refused, because a
   * dynamic group with no selector matches nothing.
   */
  selector?: string | null | undefined;
};

/**
 * Data required to create an entity relationship. The source and target are resolved from their types
 * and tokens, which must name existing entities.
 */
export type EntityRelationshipCreateRequest = {
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Token of the relationship type. An unknown token is refused. */
  relationshipType: string;
  /** Token of the source entity. */
  source: string;
  /** Entity type of the source entity, for example device. */
  sourceType: string;
  /** Token of the target entity. */
  target: string;
  /** Entity type of the target entity, for example customer. */
  targetType: string;
  /** Identifier for the new relationship, unique within the tenant. */
  token: string;
};

/** Criteria for listing entity relationships. Every facet is optional and they AND together. */
export type EntityRelationshipSearchCriteria = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
  /** Only relationships of the relationship type with this token. */
  relationshipType?: string | null | undefined;
  /** Only relationships whose source has this token. It takes effect only together with sourceType. */
  source?: string | null | undefined;
  /** Only relationships whose source is of this entity type. */
  sourceType?: string | null | undefined;
  /** Only relationships whose target has this token. It takes effect only together with targetType. */
  target?: string | null | undefined;
  /** Only relationships whose target is of this entity type. */
  targetType?: string | null | undefined;
  /** True selects relationships of tracked types and false those of untracked types. Omit for either. */
  tracked?: boolean | null | undefined;
};

/** Criteria for listing declared facet keys. */
export type FacetKeySearchCriteria = {
  /**
   * Only facet keys declared for this entity family: device, asset, area or customer. Omit for every
   * family.
   */
  memberType?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * Data required to declare, or redeclare, a facet key. The natural key, memberType and key, selects
 * the row and the remaining fields are rewritten. Only attribute-source facets can be written, so
 * there is no source field.
 */
export type FacetKeySetRequest = {
  /** The attribute key the facet declares. */
  key: string;
  /** An optional human display label for the axis. Omit to fall back to the key. */
  label?: string | null | undefined;
  /** The entity family the facet classifies: device, asset, area or customer. */
  memberType: string;
  /** The value type of the facet's attribute values: STRING, LONG, DOUBLE, BOOLEAN or JSON. */
  valueType: string;
  /** An optional vocabulary of values for the console typeahead. Omit for free-form values. */
  values?: Array<string> | null | undefined;
};

/**
 * One facet value on an existing device, asset, area or customer, addressed by token.
 * The server uses SHARED scope and the facet declaration's value type. Text is trimmed
 * as on a single attribute write; blank values are INVALID. This operation does not
 * clear attributes or create entities.
 */
export type FacetValueImportRow = {
  /** A facet key declared for this member family. */
  key: string;
  /** The member family: device, asset, area or customer. */
  memberType: string;
  /** The existing entity's token in the caller's tenant. */
  token: string;
  /** Text to validate and normalize under the facet's declared type. */
  value: string;
};

/**
 * Data required to create a geofence. The geometry is validated on write: its kind, GeoJSON shape,
 * coordinate ranges and size. Two ceilings are enforced at authoring time: the positions one fence may
 * carry (512 by default) and the fences a tenant may hold (100 by default), both set by the tenant's
 * tier. A stored geometry document is also limited to 32 KiB.
 */
export type GeoFenceCreateRequest = {
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /**
   * The geometry document, as described on GeoFence.geometry. Must declare kind POLYGON_2D; reserved
   * kinds are refused.
   */
  geometry: string;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /** Identifier for the new fence, unique within the tenant. Cannot be changed later. */
  token: string;
};

/** Criteria for listing geofences. */
export type GeoFenceSearchCriteria = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update of a geofence. Each field has three states: omit it to keep the stored value, send
 * null to clear it, or send a value to set it. A fence's token is immutable, so there is no token
 * field: create the new fence first and delete the old one if a different token is wanted.
 */
export type GeoFenceUpdateRequest = {
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /**
   * The geometry document. Required: null is refused, because a fence with no shape is not a fence.
   * Omitting it leaves the shape alone, so a rename or metadata edit is not held to the tenant's
   * position ceiling, which refuses growth rather than size.
   */
  geometry?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
};

/** One header of a pasted webhook request. */
export type HeaderInput = {
  /** The header name. */
  name: string;
  /** The header value. */
  value: string;
};

/** Data required to create an integration. */
export type IntegrationCreateRequest = {
  /** Free-text description. */
  description?: string | null | undefined;
  /** Tokens of the device types the integration may resolve devices of; at least one, at most 50. */
  deviceTypeTokens: Array<string>;
  /** Whether the integration accepts traffic. A disabled integration can be enabled later. */
  enabled: boolean;
  /**
   * The generic settings as a JSON object. Required for the generic types and refused for the
   * others. idFrom is pointer:/path, header:Name or query:name; a binary body can only name a
   * header or a query value.
   */
  generic?: string | null | undefined;
  /**
   * DEV_EUI (the default) for CHIRPSTACK_V4; DEV_EUI (the default) or DEVICE_ID for TTS_V3;
   * required, as ALIAS:custom.name, for the generic types.
   */
  identity?: string | null | undefined;
  /** Store the receive-link readings beside the decoded values. Defaults to false. */
  linkMetrics?: boolean | null | undefined;
  /** Free-form JSON the platform stores and does not interpret. */
  metadata?: string | null | undefined;
  /** Human-readable name. */
  name?: string | null | undefined;
  /** Identifier of the integration, unique within the tenant. It is part of the sender's URL. */
  token: string;
  /** CHIRPSTACK_V4, TTS_V3, GENERIC_JSON or GENERIC_BINARY. */
  type: string;
};

/** Criteria used when searching for integrations. */
export type IntegrationSearchCriteria = {
  /** Return only integrations whose scope includes the device type with this token. */
  deviceType?: string | null | undefined;
  /** Return only integrations that are enabled (true) or disabled (false). */
  enabled?: boolean | null | undefined;
  /** 1-based page number. */
  pageNumber: number;
  /** Rows per page. */
  pageSize: number;
  /** Return only integrations of this type. */
  type?: string | null | undefined;
};

/** A partial update of an integration. Omitted fields keep their stored value. */
export type IntegrationUpdateRequest = {
  /** Free-text description. Null clears it. */
  description?: string | null | undefined;
  /** Replaces the scope. At least one device type; null is refused. */
  deviceTypeTokens?: Array<string> | null | undefined;
  /** Required and unclearable. */
  enabled?: boolean | null | undefined;
  /** Replaces the generic settings; refused for the network-server types, and null is refused for the generic ones. */
  generic?: string | null | undefined;
  /** Required and unclearable; validated against the integration's type. */
  identity?: string | null | undefined;
  /** Required and unclearable. */
  linkMetrics?: boolean | null | undefined;
  /** Free-form JSON the platform stores and does not interpret. Null clears it. */
  metadata?: string | null | undefined;
  /** Human-readable name. Null clears it. */
  name?: string | null | undefined;
};

/** Fields for a new maintenance window. */
export type MaintenanceWindowCreateRequest = {
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * The weekly openings as a JSON array of {day, start, durationMinutes}, at least one and at
   * most 56. Unknown keys and out-of-range values are refused.
   */
  slots: string;
  /** An IANA time zone name such as Europe/Berlin. Local and unknown names are refused. */
  timezone: string;
  /** Identifier for the new window. A token already in use in the tenant is refused with CONFLICT. */
  token: string;
};

/** Criteria for searching maintenance windows. Results are newest first. */
export type MaintenanceWindowSearchCriteria = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/** A partial update to a maintenance window: omit a field to leave it alone. */
export type MaintenanceWindowUpdateRequest = {
  /** New description, or null to clear it. */
  description?: string | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
  /** New weekly openings (validated as on create). An explicit null is refused. */
  slots?: string | null | undefined;
  /** New time zone. An explicit null or an unknown zone is refused. */
  timezone?: string | null | undefined;
};

/** Fields for a new metric definition. */
export type MetricDefinitionCreateRequest = {
  /**
   * The value type: DOUBLE, INT, BOOLEAN or STRING. DOUBLE, INT and BOOLEAN (stored as 0 or 1) are
   * numeric readings; a STRING reading is stored as text (up to 4096 bytes) and is never aggregated.
   */
  dataType: string;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /** Optional semantic tag, such as a Web of Things type. */
  descriptor?: string | null | undefined;
  /** Token of the profile to declare the metric on. An unknown token fails the request. */
  deviceProfileToken: string;
  /** Allowed values as a JSON array of strings. Must be valid JSON. */
  enum?: string | null | undefined;
  /**
   * A formula, which makes the new metric calculated: its value is computed from the
   * profile's measured metrics instead of reported by devices. Omit it for a measured
   * metric. Which of the two a metric is cannot be changed later. At most 1024 bytes and not
   * blank. The formula is checked when the profile is published, not here; use
   * testMetricFormula to check it sooner. It may read up to 8 numbers from the device's
   * metadata as `device.name`; naming one is declaring it, and a device whose metadata lacks
   * it gets no value for the reading.
   */
  expression?: string | null | undefined;
  /** Largest value accepted for a DOUBLE or INT metric. */
  maxValue?: number | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /**
   * The key measurements will use for this metric, at most 128 characters. A key the
   * profile already declares is refused with CONFLICT.
   */
  metricKey: string;
  /** Smallest value accepted for a DOUBLE or INT metric. */
  minValue?: number | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * The Brick point class of the metric's series: a class of the enabled brick pack that is a
   * brick:Point. A custom-prefix class cannot be shown to be one and is refused.
   */
  semanticPointClass?: string | null | undefined;
  /**
   * The quantity or property the metric observes: an OBSERVABLE_PROPERTY term of an enabled
   * vocabulary pack, as a CURIE or full IRI. Fails with INVALID_ARGUMENT naming the term when
   * it is unknown, of another kind, deprecated or outside the enabled vocabularies. Stored
   * as an expanded IRI.
   */
  semanticProperty?: string | null | undefined;
  /** Identifier for the new metric definition. A token already in use in the tenant is refused with CONFLICT. */
  token: string;
  /** Unit of measure, such as a UCUM code (Cel, kW). */
  unit?: string | null | undefined;
};

/** Criteria for searching metric definitions. Results are newest first. */
export type MetricDefinitionSearchCriteria = {
  /** Return only definitions on the profile with this token. An unknown token matches nothing. */
  deviceProfile?: string | null | undefined;
  /** Return only definitions with exactly this metric key. */
  metricKey?: string | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * A partial update to a metric definition. Omit a field to leave the stored value alone,
 * send a value to set it, or send an explicit null to clear it; the fields that cannot be
 * cleared say so. The definition is named by the mutation's token argument, so there is no
 * token here. Any refusal leaves the definition unchanged.
 */
export type MetricDefinitionUpdateRequest = {
  /** New value type: DOUBLE, INT, BOOLEAN or STRING. An explicit null is refused. */
  dataType?: string | null | undefined;
  /** New description, or null to clear it. */
  description?: string | null | undefined;
  /** New semantic tag, or null to clear it. */
  descriptor?: string | null | undefined;
  /**
   * Token of another profile to move the definition to. An explicit null or a blank value
   * is refused, and an unknown token fails the whole update.
   */
  deviceProfileToken?: string | null | undefined;
  /** New allowed values as a JSON array of strings, or null to allow any value. */
  enum?: string | null | undefined;
  /**
   * New formula for a calculated metric. Refused on a measured metric, which cannot become
   * calculated. A null or blank value is refused on a calculated metric, which cannot become
   * measured; delete it and create a new metric instead.
   */
  expression?: string | null | undefined;
  /** New upper bound, or null to remove it. */
  maxValue?: number | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /**
   * New key for the metric, unique within the profile the definition ends up in. An
   * explicit null or a blank value is refused.
   */
  metricKey?: string | null | undefined;
  /** New lower bound, or null to remove it. */
  minValue?: number | null | undefined;
  /** New name, or null to clear it. */
  name?: string | null | undefined;
  /** New Brick point class, or null to clear it. Omit to leave it alone. */
  semanticPointClass?: string | null | undefined;
  /** New observed property, or null to clear it. Omit to leave it alone. */
  semanticProperty?: string | null | undefined;
  /** New unit, or null to clear it. */
  unit?: string | null | undefined;
};

/** One typed value for testMetricFormula: a measured input of the sample, or a device constant. */
export type MetricValueInput = {
  /** The measured metric's key, or the device constant's name. */
  key: string;
  /**
   * The value as a device would send it, such as `230.5`, `12` or `true`; for a device
   * constant, a number such as `1.02`.
   */
  value: string;
};

/** Which page of results to return. */
export type PaginationInput = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/** Which input of an uplink a decoder reads. An uplink without it fails to decode with missing_input. */
export type PayloadDecoderInput =
  /** The object a network server already decoded. */
  | 'DECODED'
  /** The raw frame: a LoRaWAN payload, or a binary webhook body. */
  | 'FRAME'
  /** A JSON item from a generic webhook. */
  | 'JSON';

/**
 * The engine a payload decoder runs on. Only CEL is executable; a WASM document is refused with
 * UNSUPPORTED_DECODER_KIND.
 */
export type PayloadDecoderKind =
  /** Expressions in a bounded, loop-free expression language over a library of byte and bit readers. */
  | 'CEL'
  /** Reserved. Refused wherever a decoder is saved or published. */
  | 'WASM';

/**
 * A decoder and one input to run it over. Name at most one of frameHex, frameBase64, json,
 * webhookBody and sampleId; naming none runs only the saved vectors.
 */
export type PayloadDecoderTestInput = {
  /** With webhookBody: the request's content type. A network server integration refuses a non-JSON one. */
  contentType?: string | null | undefined;
  /** The decoder document as JSON text. Omit to test the profile's saved draft decoder. */
  document?: string | null | undefined;
  /** The LoRaWAN uplink frame counter, for a frame given as hex or base64. */
  fCnt?: number | null | undefined;
  /** The LoRaWAN application port, for a frame given as hex or base64. */
  fPort?: number | null | undefined;
  /** The frame as base64. At most 4096 bytes once decoded. */
  frameBase64?: string | null | undefined;
  /** The frame as hex; whitespace is ignored. At most 4096 bytes once decoded. */
  frameHex?: string | null | undefined;
  /** With webhookBody: the request headers, which a generic integration may read its device id from. */
  headers?: Array<HeaderInput> | null | undefined;
  /** Token of the stored integration whose type and settings parse webhookBody. */
  integrationToken?: string | null | undefined;
  /** A JSON object, given to the decoder's JSON or DECODED input, whichever it declares. */
  json?: string | null | undefined;
  /** With webhookBody: the message-type path segment some network servers post each message type to. */
  messageType?: string | null | undefined;
  /** Token of the profile whose draft metrics the decoder is checked against. */
  profileToken: string;
  /** With webhookBody: the query parameters, such as the event type of a network server. */
  query?: Array<QueryParamInput> | null | undefined;
  /**
   * Load the input from a stored failure sample of this profile instead. Running a decoder
   * over a sample reveals its bytes, so this needs device:write, not device:read. A sample of
   * another tenant or profile is NOT_FOUND.
   */
  sampleId?: string | number | null | undefined;
  /**
   * A whole network-server or generic webhook body, up to 256 KiB, parsed by the same code
   * that parses it at ingest. Needs integrationToken.
   */
  webhookBody?: string | null | undefined;
};

/**
 * Data required to create a provisioning profile. The provision secret is not chosen by the caller:
 * the server generates it and returns it once in the response.
 */
export type ProvisioningProfileCreateRequest = {
  /**
   * Type of credential to issue. When sent it must be a type provisioning can mint; for a
   * certificate profile it must be X509_CERTIFICATE.
   */
  credentialType?: string | null | undefined;
  /** Free-text description, up to 1024 characters. */
  description?: string | null | undefined;
  /**
   * Token of the device type of every device the profile registers, and the only type it will adopt.
   * An unknown token is refused.
   */
  deviceTypeToken: string;
  /** Whether the profile accepts registrations. */
  enabled: boolean;
  /** When the profile stops accepting registrations, as an RFC 3339 timestamp. Omit for never. */
  expiresAt?: string | null | undefined;
  /** The most devices the profile may register; at least 1. Omit or send null for no cap. */
  maxDevices?: number | null | undefined;
  /** Caller-defined metadata. Must be valid JSON; an empty string means none. */
  metadata?: string | null | undefined;
  /** Human-readable name, up to 128 characters. */
  name?: string | null | undefined;
  /**
   * The key a fleet presents to register itself. Refused when empty or whitespace-only, and unique
   * within the tenant. A padded value is stored exactly as sent.
   */
  provisionKey: string;
  /**
   * ALLOW_NEW registers a device that does not exist yet and adopts an earmarked one;
   * CHECK_PRE_PROVISIONED registers only earmarked devices that already exist. Neither adopts a
   * device that was not earmarked for the profile.
   */
  strategy: string;
  /** Identifier for the new profile, unique within the tenant. Cannot be changed later. */
  token: string;
  /**
   * Makes this a certificate profile: its devices authenticate by a client certificate whose
   * chain reaches this trust anchor, and it has no provision secret. credentialType, when
   * sent, must be X509_CERTIFICATE. A tenant may hold eight certificate profiles. A device
   * earmarked for one must have the token derived from its externalId, and takes it when the
   * token is left empty.
   */
  trustAnchorToken?: string | null | undefined;
};

/** Criteria for listing provisioning profiles. Every facet is optional and they AND together. */
export type ProvisioningProfileSearchCriteria = {
  /** Only profiles that register devices of the device type with this token. */
  deviceType?: string | null | undefined;
  /** True selects enabled profiles and false disabled ones. Omit for either. */
  enabled?: boolean | null | undefined;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
  /** Only profiles with this strategy: ALLOW_NEW or CHECK_PRE_PROVISIONED. */
  strategy?: string | null | undefined;
};

/**
 * A partial update of a provisioning profile. Each field has three states: omit it to keep the stored
 * value, send null to clear it, or send a value to set it. The token is not here because the
 * mutation's token argument names the profile. The credential type cannot be edited and the secret is
 * replaced only by rotateProvisioningProfileSecret.
 */
export type ProvisioningProfileUpdateRequest = {
  /** Free-text description; null clears it. */
  description?: string | null | undefined;
  /**
   * Device type stamped onto auto-created devices. Null is refused, and an unknown token refuses the
   * whole update.
   */
  deviceTypeToken?: string | null | undefined;
  /** Whether the profile accepts registrations. Null is refused rather than read as false. */
  enabled?: boolean | null | undefined;
  /**
   * When the profile stops accepting registrations, as an RFC 3339 timestamp. Null, or an empty
   * string, means never expires.
   */
  expiresAt?: string | null | undefined;
  /**
   * The most devices the profile may register; at least 1. Null removes the cap. Lowering it
   * below the number already registered only refuses further registrations.
   */
  maxDevices?: number | null | undefined;
  /** New metadata (valid JSON, replacing the stored document), or null to clear it. */
  metadata?: string | null | undefined;
  /** Human-readable name; null clears it. */
  name?: string | null | undefined;
  /**
   * The key a fleet presents to register itself. Required: null is refused, because a blank key
   * authenticates nothing. The secret is not editable here; rotateProvisioningProfileSecret replaces
   * it.
   */
  provisionKey?: string | null | undefined;
  /**
   * ALLOW_NEW or CHECK_PRE_PROVISIONED. Required: null is refused. Validated against the known
   * strategies when sent.
   */
  strategy?: string | null | undefined;
  /**
   * Re-points a certificate profile at another trust anchor. Null is refused, and so is naming
   * an anchor on a profile that authenticates by secret.
   */
  trustAnchorToken?: string | null | undefined;
};

/** One query parameter of a pasted webhook request. */
export type QueryParamInput = {
  /** The parameter name. */
  name: string;
  /** The parameter value. */
  value: string;
};

/** (Preview: may change in a minor release.) RunAutomationReviewInput parameters. */
export type RunAutomationReviewInput = {
  /** (Preview: may change in a minor release.) The device tokens selected for replay. */
  deviceTokens: Array<string>;
  /** (Preview: may change in a minor release.) The expectations to evaluate against the comparison. */
  expectations?: Array<AutomationReviewExpectationInputValue> | null | undefined;
  /** (Preview: may change in a minor release.) The profile whose draft is reviewed. */
  profileToken: string;
  /** (Preview: may change in a minor release.) A caller-generated idempotency key for this review request. */
  requestId: string;
  /** (Preview: may change in a minor release.) The changed rule token, when one rule is compared. */
  ruleToken?: string | null | undefined;
  /** (Preview: may change in a minor release.) The maximum pairing shift, in seconds; null uses the engine default. */
  shiftWindowSeconds?: number | null | undefined;
  /** (Preview: may change in a minor release.) The incident and normal replay windows. */
  windows: Array<AutomationReviewWindowInput>;
};

/** Which integration's unregistered devices to return, and the page. Most recently seen first. */
export type UnregisteredIntegrationDeviceSearchCriteria = {
  /** Token of the integration. An unknown token matches nothing. */
  integration: string;
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/**
 * Preview. Settings for in-place certificate renewal on a provisioning profile. Omitted fields keep
 * their stored values. Explicit nulls are refused.
 */
export type X509RenewalPolicyInput = {
  /** Enable or disable in-place certificate renewal. New profiles default to disabled. */
  enabled?: boolean | null | undefined;
  /** Seconds after expiry during which renewal is allowed, from 0 to 604800. Defaults to zero. */
  graceSeconds?: number | null | undefined;
  /** Retire the predecessor on the replacement's first successful grant. Defaults to false. */
  retireOnFirstUse?: boolean | null | undefined;
};

export type AgentProposalsQueryVariables = Exact<{
  criteria: AgentProposalSearchCriteria;
}>;


export type AgentProposalsQuery = { agentProposals: { results: Array<{ token: string, kind: AgentProposalKind, state: AgentProposalState, payload: string, targets: Array<string>, digest: string, impact: string, targetCount: number, proposerPrincipal: string, proposerClient: string, clientAttested: boolean, rationale: string | null, policyVersion: number, requiredApprovals: number, reasons: Array<string>, createdAt: string, expiresAt: string, decidedAt: string | null, decidedBy: string | null, note: string | null, approvals: Array<{ principal: string, approvedAt: string }> }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AgentProposalDetailQueryVariables = Exact<{
  token: string;
}>;


export type AgentProposalDetailQuery = { agentProposal: { token: string, kind: AgentProposalKind, state: AgentProposalState, payload: string, targets: Array<string>, digest: string, impact: string, targetCount: number, proposerPrincipal: string, proposerClient: string, clientAttested: boolean, rationale: string | null, policyVersion: number, requiredApprovals: number, reasons: Array<string>, createdAt: string, expiresAt: string, decidedAt: string | null, decidedBy: string | null, note: string | null, approvals: Array<{ principal: string, approvedAt: string }> } };

export type ApproveAgentProposalMutationVariables = Exact<{
  token: string;
  digest: string;
}>;


export type ApproveAgentProposalMutation = { approveAgentProposal: { token: string, state: AgentProposalState, reasons: Array<string> } };

export type RejectAgentProposalMutationVariables = Exact<{
  token: string;
  note?: string | null | undefined;
}>;


export type RejectAgentProposalMutation = { rejectAgentProposal: { token: string } };

export type AlarmsQueryVariables = Exact<{
  criteria: AlarmSearchCriteria;
}>;


export type AlarmsQuery = { alarms: { results: Array<{ id: string, token: string, originatorType: string, originatorId: string, originatorToken: string | null, alarmKey: string, metricKey: string, state: string, acknowledged: boolean, severity: string, raisedTime: string | null, clearedTime: string | null, acknowledgedTime: string | null, acknowledgedBy: string | null, lastValue: number | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AlarmsNamedQueryVariables = Exact<{
  criteria: AlarmSearchCriteria;
}>;


export type AlarmsNamedQuery = { alarms: { results: Array<{ id: string, token: string, originatorType: string, originatorId: string, originatorToken: string | null, alarmKey: string, alarmName: string | null, originatorName: string | null, metricKey: string, state: string, acknowledged: boolean, acknowledgedTime: string | null, clearedTime: string | null, severity: string, raisedTime: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AlarmNamesQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type AlarmNamesQuery = { alarmsByToken: Array<{ token: string, alarmName: string | null, originatorName: string | null }> };

export type AcknowledgeAlarmMutationVariables = Exact<{
  token: string;
}>;


export type AcknowledgeAlarmMutation = { acknowledgeAlarm: { id: string } };

export type AcknowledgeAlarmsMutationVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type AcknowledgeAlarmsMutation = { acknowledgeAlarms: { acknowledged: Array<{ token: string }>, refusals: Array<{ token: string, code: string, reason: string }> } };

export type ClearAlarmMutationVariables = Exact<{
  token: string;
}>;


export type ClearAlarmMutation = { clearAlarm: { id: string } };

export type AlarmStreamSubscriptionVariables = Exact<{
  originatorType?: string | null | undefined;
  originatorToken?: string | null | undefined;
  state?: string | null | undefined;
  severity?: string | null | undefined;
  alarmKey?: string | null | undefined;
}>;


export type AlarmStreamSubscription = { alarmStream: { eventType: string, alarmToken: string, originatorType: string, originatorId: string, originatorToken: string | null, alarmKey: string, metricKey: string, state: string, severity: string, previousSeverity: string | null, acknowledged: boolean, acknowledgedBy: string | null, lastValue: number | null, raisedTime: string | null, occurredTime: string } };

export type AreasQueryVariables = Exact<{
  criteria: AreaSearchCriteria;
}>;


export type AreasQuery = { areas: { results: Array<{ id: string, token: string, name: string | null, description: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, areaType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AreaByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type AreaByTokenQuery = { areasByToken: Array<{ id: string, token: string, name: string | null, description: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, areaType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } }> };

export type CreateAreaMutationVariables = Exact<{
  request?: AreaCreateRequest | null | undefined;
}>;


export type CreateAreaMutation = { createArea: { id: string, token: string, name: string | null, description: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, areaType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } } };

export type UpdateAreaMutationVariables = Exact<{
  token: string;
  request: AreaUpdateRequest;
  expectedUpdatedAt?: string | null | undefined;
}>;


export type UpdateAreaMutation = { updateArea: { id: string, token: string, name: string | null, description: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, areaType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } } };

export type DeleteAreaMutationVariables = Exact<{
  token: string;
}>;


export type DeleteAreaMutation = { deleteArea: boolean };

export type AreaTypesQueryVariables = Exact<{
  criteria: AreaTypeSearchCriteria;
}>;


export type AreaTypesQuery = { areaTypes: { results: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AreaTypeByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type AreaTypeByTokenQuery = { areaTypesByToken: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null }> };

export type CreateAreaTypeMutationVariables = Exact<{
  request?: AreaTypeCreateRequest | null | undefined;
}>;


export type CreateAreaTypeMutation = { createAreaType: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null } };

export type UpdateAreaTypeMutationVariables = Exact<{
  token: string;
  request: AreaTypeUpdateRequest;
}>;


export type UpdateAreaTypeMutation = { updateAreaType: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null } };

export type DeleteAreaTypeMutationVariables = Exact<{
  token: string;
}>;


export type DeleteAreaTypeMutation = { deleteAreaType: boolean };

export type AssetsQueryVariables = Exact<{
  criteria: AssetSearchCriteria;
}>;


export type AssetsQuery = { assets: { results: Array<{ id: string, token: string, name: string | null, description: string | null, metadata: string | null, properties: string | null, createdAt: string | null, updatedAt: string | null, assetType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AssetByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type AssetByTokenQuery = { assetsByToken: Array<{ id: string, token: string, name: string | null, description: string | null, metadata: string | null, properties: string | null, createdAt: string | null, updatedAt: string | null, assetType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } }> };

export type CreateAssetMutationVariables = Exact<{
  request?: AssetCreateRequest | null | undefined;
}>;


export type CreateAssetMutation = { createAsset: { id: string, token: string, name: string | null, description: string | null, metadata: string | null, properties: string | null, createdAt: string | null, updatedAt: string | null, assetType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } } };

export type UpdateAssetMutationVariables = Exact<{
  token: string;
  request: AssetUpdateRequest;
  expectedUpdatedAt?: string | null | undefined;
}>;


export type UpdateAssetMutation = { updateAsset: { id: string, token: string, name: string | null, description: string | null, metadata: string | null, properties: string | null, createdAt: string | null, updatedAt: string | null, assetType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } } };

export type DeleteAssetMutationVariables = Exact<{
  token: string;
}>;


export type DeleteAssetMutation = { deleteAsset: boolean };

export type AssetTypesQueryVariables = Exact<{
  criteria: AssetTypeSearchCriteria;
}>;


export type AssetTypesQuery = { assetTypes: { results: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, propertySchema: string | null, activeVersion: number | null, createdAt: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AssetTypeByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type AssetTypeByTokenQuery = { assetTypesByToken: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, propertySchema: string | null, activeVersion: number | null, createdAt: string | null }> };

export type CreateAssetTypeMutationVariables = Exact<{
  request?: AssetTypeCreateRequest | null | undefined;
}>;


export type CreateAssetTypeMutation = { createAssetType: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, propertySchema: string | null, activeVersion: number | null, createdAt: string | null } };

export type UpdateAssetTypeMutationVariables = Exact<{
  token: string;
  request: AssetTypeUpdateRequest;
}>;


export type UpdateAssetTypeMutation = { updateAssetType: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, propertySchema: string | null, activeVersion: number | null, createdAt: string | null } };

export type DeleteAssetTypeMutationVariables = Exact<{
  token: string;
}>;


export type DeleteAssetTypeMutation = { deleteAssetType: boolean };

export type AssetParentQueryVariables = Exact<{
  token: string;
}>;


export type AssetParentQuery = { assetParent: { id: string, token: string, name: string | null } | null };

export type AssetAncestorsQueryVariables = Exact<{
  token: string;
}>;


export type AssetAncestorsQuery = { assetAncestors: Array<{ id: string, token: string, name: string | null }> };

export type AssetChildrenQueryVariables = Exact<{
  parentToken?: string | null | undefined;
  pagination: PaginationInput;
}>;


export type AssetChildrenQuery = { assetChildren: { results: Array<{ id: string, token: string, name: string | null, assetType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type SetAssetParentMutationVariables = Exact<{
  childToken: string;
  parentToken: string;
}>;


export type SetAssetParentMutation = { setAssetParent: { id: string, token: string } };

export type ClearAssetParentMutationVariables = Exact<{
  childToken: string;
}>;


export type ClearAssetParentMutation = { clearAssetParent: boolean };

export type AssetTypeVersionsQueryVariables = Exact<{
  token: string;
}>;


export type AssetTypeVersionsQuery = { assetTypeVersions: Array<{ version: number, label: string | null, description: string | null, publishedAt: string, publishedBy: string | null, propertySchema: string }> };

export type ActiveAssetTypeVersionQueryVariables = Exact<{
  token: string;
}>;


export type ActiveAssetTypeVersionQuery = { activeAssetTypeVersion: { version: number, label: string | null, publishedAt: string, propertySchema: string } | null };

export type PublishAssetTypeMutationVariables = Exact<{
  token: string;
  label?: string | null | undefined;
  description?: string | null | undefined;
}>;


export type PublishAssetTypeMutation = { publishAssetType: { version: number } };

export type RollbackAssetTypeMutationVariables = Exact<{
  token: string;
  version: number;
}>;


export type RollbackAssetTypeMutation = { rollbackAssetType: { token: string, activeVersion: number | null } };

export type AuditEventsQueryVariables = Exact<{
  criteria: AuditEventSearchCriteria;
}>;


export type AuditEventsQuery = { auditEvents: { results: Array<{ id: string, occurredTime: string, category: string, actor: string, operation: string, tableName: string | null, entityPk: string | null, entityLabel: string | null, rowsAffected: number }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AutomationReviewsQueryVariables = Exact<{
  criteria: AutomationReviewSearchCriteria;
}>;


export type AutomationReviewsQuery = { automationReviews: { results: Array<{ token: string, profileToken: string | null, ruleToken: string | null, kind: AutomationReviewKind, state: AutomationReviewState, outcome: AutomationReviewOutcome, createdBy: string, createdAt: string, approvedAt: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } | null };

export type AutomationReviewDetailQueryVariables = Exact<{
  token: string;
}>;


export type AutomationReviewDetailQuery = { automationReview: { consumedVersion: number | null, token: string, profileToken: string | null, ruleToken: string | null, kind: AutomationReviewKind, state: AutomationReviewState, outcome: AutomationReviewOutcome, reviewDigest: string, draftDigest: string, baselineDigest: string, baselineVersion: number, createdBy: string, createdAt: string, requiredApprovals: number, approvedAt: string | null, expiresAt: string | null, decidedBy: string | null, decidedAt: string | null, note: string | null, draftAuthors: Array<string> | null, reasons: Array<string> | null, deviceTokens: Array<string> | null, shiftWindowSeconds: number | null, inputDigest: string | null, resultDigest: string | null, engineBuild: string | null, result: string | null, matchesCurrentDraft: boolean | null, profileChanges: Array<{ area: AutomationReviewProfileChangeArea, key: string, change: AutomationReviewProfileChangeType, automation: boolean }> | null, approvals: Array<{ principal: string, approvedAt: string, policyRevision: number }> | null, windows: Array<{ role: AutomationReviewWindowRole, start: string, end: string }> | null, expectationInputs: Array<{ window: AutomationReviewWindowRole, name: string | null, expect: string }> | null, fidelity: { status: string, reasons: Array<string>, label: string } | null, expectations: Array<{ index: number, name: string, window: AutomationReviewWindowRole, verdict: AutomationReviewVerdict, baseline: AutomationReviewVerdict, reason: string, baselineReason: string, evidence: Array<{ device: string, at: string, value: number | null, spanSeconds: number }> }> | null, windowResults: Array<{ role: AutomationReviewWindowRole, start: string, end: string, leadInStart: string, stream: string, firstSeq: string, lastSeq: string, inputDigest: string, degraded: Array<string>, changesTruncated: boolean, counts: { unchanged: number, added: number, removed: number, shifted: number, contentChanged: number }, devices: Array<{ device: string, stateBase: AutomationReviewStartState, stateDraft: AutomationReviewStartState, divergence: string | null, lateBase: number, lateDraft: number, first: string | null, last: string | null, readings: Array<{ key: string, count: number }>, versions: Array<{ key: string, count: number }> }>, changes: Array<{ kind: AutomationReviewChangeKind, device: string, subject: string, discriminator: string, baseAt: string | null, draftAt: string | null, shiftSeconds: number, contentChanged: boolean, afterDivergence: boolean, baseContent: { severity: string | null, payload: string | null, relativeExpirySeconds: number | null, expiryLabel: string | null, configDigest: string | null, bodyDigest: string | null, method: string | null } | null, draftContent: { severity: string | null, payload: string | null, relativeExpirySeconds: number | null, expiryLabel: string | null, configDigest: string | null, bodyDigest: string | null, method: string | null } | null, reading: { device: string, at: string, value: number | null, spanSeconds: number } }> }> | null } | null };

export type RunAutomationReviewMutationVariables = Exact<{
  input: RunAutomationReviewInput;
}>;


export type RunAutomationReviewMutation = { runAutomationReview: { token: string } | null };

export type ApproveAutomationReviewMutationVariables = Exact<{
  token: string;
  digest: string;
}>;


export type ApproveAutomationReviewMutation = { approveAutomationReview: { token: string, state: AutomationReviewState } | null };

export type RejectAutomationReviewMutationVariables = Exact<{
  token: string;
  note?: string | null | undefined;
}>;


export type RejectAutomationReviewMutation = { rejectAutomationReview: { token: string, state: AutomationReviewState } | null };

export type AutomationReviewPolicyQueryVariables = Exact<{
  profileToken: string;
}>;


export type AutomationReviewPolicyQuery = { automationReviewPolicy: { profileToken: string, revision: number, updatedBy: string | null, updatedAt: string | null, effective: { required: boolean, requiredApprovals: number, allowSelfApproval: boolean, approvalTtlSeconds: number, stepUpMaxAgeSeconds: number }, pendingChange: { token: string, proposedBy: string, proposedAt: string, effectiveAt: string | null, state: AutomationReviewPolicyChangeState, decidedBy: string | null, decidedAt: string | null, proposed: { required: boolean, requiredApprovals: number, allowSelfApproval: boolean, approvalTtlSeconds: number, stepUpMaxAgeSeconds: number } | null } | null } | null };

export type SetAutomationReviewPolicyMutationVariables = Exact<{
  profileToken: string;
  settings: AutomationReviewPolicyInput;
}>;


export type SetAutomationReviewPolicyMutation = { setAutomationReviewPolicy: { applied: boolean, policy: { profileToken: string, revision: number, updatedBy: string | null, updatedAt: string | null, effective: { required: boolean, requiredApprovals: number, allowSelfApproval: boolean, approvalTtlSeconds: number, stepUpMaxAgeSeconds: number }, pendingChange: { token: string, proposedBy: string, proposedAt: string, effectiveAt: string | null, state: AutomationReviewPolicyChangeState, decidedBy: string | null, decidedAt: string | null, proposed: { required: boolean, requiredApprovals: number, allowSelfApproval: boolean, approvalTtlSeconds: number, stepUpMaxAgeSeconds: number } | null } | null } | null } | null };

export type ApproveAutomationReviewPolicyChangeMutationVariables = Exact<{
  token: string;
}>;


export type ApproveAutomationReviewPolicyChangeMutation = { approveAutomationReviewPolicyChange: { profileToken: string, revision: number, updatedBy: string | null, updatedAt: string | null, effective: { required: boolean, requiredApprovals: number, allowSelfApproval: boolean, approvalTtlSeconds: number, stepUpMaxAgeSeconds: number }, pendingChange: { token: string, proposedBy: string, proposedAt: string, effectiveAt: string | null, state: AutomationReviewPolicyChangeState, decidedBy: string | null, decidedAt: string | null, proposed: { required: boolean, requiredApprovals: number, allowSelfApproval: boolean, approvalTtlSeconds: number, stepUpMaxAgeSeconds: number } | null } | null } | null };

export type CancelAutomationReviewPolicyChangeMutationVariables = Exact<{
  token: string;
}>;


export type CancelAutomationReviewPolicyChangeMutation = { cancelAutomationReviewPolicyChange: { profileToken: string, revision: number, updatedBy: string | null, updatedAt: string | null, effective: { required: boolean, requiredApprovals: number, allowSelfApproval: boolean, approvalTtlSeconds: number, stepUpMaxAgeSeconds: number }, pendingChange: { token: string, proposedBy: string, proposedAt: string, effectiveAt: string | null, state: AutomationReviewPolicyChangeState, decidedBy: string | null, decidedAt: string | null, proposed: { required: boolean, requiredApprovals: number, allowSelfApproval: boolean, approvalTtlSeconds: number, stepUpMaxAgeSeconds: number } | null } | null } | null };

export type AutomationReviewBreakGlassQueryVariables = Exact<{
  profileToken: string;
}>;


export type AutomationReviewBreakGlassQuery = { automationReviewBreakGlass: Array<{ action: AutomationReviewBreakGlassAction, target: string, reason: string, actor: string, at: string }> | null };

export type PreviewSelectorQueryVariables = Exact<{
  memberType: string;
  selector: string;
  pagination: PaginationInput;
}>;


export type PreviewSelectorQuery = { previewSelector: { valid: boolean, error: string | null, members: { results: Array<{ id: string, token: string }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } | null } };

export type DynamicGroupsQueryVariables = Exact<{
  criteria: EntityGroupSearchCriteria;
}>;


export type DynamicGroupsQuery = { entityGroups: { results: Array<{ id: string, token: string, name: string | null, memberType: string, membershipMode: string, selector: string | null }>, pagination: { totalRecords: number | null } } };

export type GroupMembersQueryVariables = Exact<{
  tokens: Array<string> | string;
  pagination: PaginationInput;
}>;


export type GroupMembersQuery = { entityGroupsByToken: Array<{ token: string, members: { results: Array<{ id: string, token: string }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } }> };

export type BulkChangesQueryVariables = Exact<{
  criteria: BulkChangeSearchCriteria;
}>;


export type BulkChangesQuery = { bulkChanges: { results: Array<{ token: string, name: string, kind: string, dispatch: BulkChangeDispatch, evidence: BulkChangeEvidence, createdAt: string | null, targetCount: number }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type BulkChangeDetailFieldsFragment = { token: string, name: string, kind: string, dispatch: BulkChangeDispatch, evidence: BulkChangeEvidence, createdAt: string | null, initiator: string, targetKind: string, targetCount: number, executor: BulkChangeExecutorState, pauseReason: string | null, holdCode: string | null, holdSince: string | null, lastProgressAt: string | null, lastErrorCode: string | null, contractVersion: number, contractDigest: string, reversalOf: { token: string } | null, safety: { effectivePostsPerSecond: number, effectiveFailureThreshold: number | null, effectiveAmbiguityThreshold: number | null }, progress: { planned: number, posted: number, refused: number, skipped: number, cancelled: number, confirmed: number, serverApplied: number, failed: number, superseded: number, ambiguous: number, resolved: number, awaitingEvidence: number } };

export type BulkChangeQueryVariables = Exact<{
  token: string;
}>;


export type BulkChangeQuery = { bulkChange: { lastErrorAt: string | null, token: string, name: string, kind: string, dispatch: BulkChangeDispatch, evidence: BulkChangeEvidence, createdAt: string | null, initiator: string, targetKind: string, targetCount: number, executor: BulkChangeExecutorState, pauseReason: string | null, holdCode: string | null, holdSince: string | null, lastProgressAt: string | null, lastErrorCode: string | null, contractVersion: number, contractDigest: string, progress: { retrying: number, planned: number, posted: number, refused: number, skipped: number, cancelled: number, confirmed: number, serverApplied: number, failed: number, superseded: number, ambiguous: number, resolved: number, awaitingEvidence: number }, reversalOf: { token: string } | null, safety: { effectivePostsPerSecond: number, effectiveFailureThreshold: number | null, effectiveAmbiguityThreshold: number | null } } | null };

export type BulkChangeWithoutRetryDiagnosticsQueryVariables = Exact<{
  token: string;
}>;


export type BulkChangeWithoutRetryDiagnosticsQuery = { bulkChange: { token: string, name: string, kind: string, dispatch: BulkChangeDispatch, evidence: BulkChangeEvidence, createdAt: string | null, initiator: string, targetKind: string, targetCount: number, executor: BulkChangeExecutorState, pauseReason: string | null, holdCode: string | null, holdSince: string | null, lastProgressAt: string | null, lastErrorCode: string | null, contractVersion: number, contractDigest: string, reversalOf: { token: string } | null, safety: { effectivePostsPerSecond: number, effectiveFailureThreshold: number | null, effectiveAmbiguityThreshold: number | null }, progress: { planned: number, posted: number, refused: number, skipped: number, cancelled: number, confirmed: number, serverApplied: number, failed: number, superseded: number, ambiguous: number, resolved: number, awaitingEvidence: number } } | null };

export type BulkChangeContractQueryVariables = Exact<{
  token: string;
}>;


export type BulkChangeContractQuery = { bulkChange: { contractDigest: string, contract: string } | null };

export type BulkChangeLinesQueryVariables = Exact<{
  token: string;
  criteria: BulkChangeLineSearchCriteria;
}>;


export type BulkChangeLinesQuery = { bulkChangeLines: { results: Array<{ ordinal: number, targetToken: string | null, redacted: boolean, posting: BulkChangeLinePosting, settlement: BulkChangeLineSettlement | null, code: string | null, detail: string | null, lastErrorCode: string | null }>, pagination: { pageEnd: number | null, totalRecords: number | null } } };

export type PlanBulkChangeQueryVariables = Exact<{
  request: BulkChangeCreateRequest;
}>;


export type PlanBulkChangeQuery = { planBulkChange: { admittedCount: number, refusedCount: number, planDigest: string, refusals: Array<{ ordinal: number, token: string, code: string }> } };

export type CreateBulkChangeMutationVariables = Exact<{
  request: BulkChangeCreateRequest;
}>;


export type CreateBulkChangeMutation = { createBulkChange: { token: string, planDigest: string } };

export type StartBulkChangeMutationVariables = Exact<{
  token: string;
  contractDigest: string;
}>;


export type StartBulkChangeMutation = { startBulkChange: { dispatch: BulkChangeDispatch } };

export type PauseBulkChangeMutationVariables = Exact<{
  token: string;
}>;


export type PauseBulkChangeMutation = { pauseBulkChange: { dispatch: BulkChangeDispatch } };

export type AbortBulkChangeMutationVariables = Exact<{
  token: string;
}>;


export type AbortBulkChangeMutation = { abortBulkChange: { dispatch: BulkChangeDispatch } };

export type PreviewBulkChangeResumeQueryVariables = Exact<{
  token: string;
  safety?: BulkChangeSafetyInput | null | undefined;
}>;


export type PreviewBulkChangeResumeQuery = { previewBulkChangeResume: { withinContract: boolean, thresholdStillExceeded: boolean, contractDigest: string, contract: string } };

export type ResumeBulkChangeMutationVariables = Exact<{
  token: string;
  safety?: BulkChangeSafetyInput | null | undefined;
  contractDigest: string;
}>;


export type ResumeBulkChangeMutation = { resumeBulkChange: { dispatch: BulkChangeDispatch } };

export type PreviewBulkChangeReversalQueryVariables = Exact<{
  request: BulkChangeReversalRequest;
}>;


export type PreviewBulkChangeReversalQuery = { previewBulkChangeReversal: { reversibleCount: number, changedSinceCount: number, redactedCount: number, alreadyReversedCount: number, notPostedCount: number, planDigest: string } };

export type ReverseBulkChangeMutationVariables = Exact<{
  request: BulkChangeReversalRequest;
}>;


export type ReverseBulkChangeMutation = { reverseBulkChange: { token: string, planDigest: string } };

export type DeviceCredentialsQueryVariables = Exact<{
  criteria: DeviceCredentialSearchCriteria;
}>;


export type DeviceCredentialsQuery = { deviceCredentials: { results: Array<{ id: string, token: string, credentialType: string, credentialId: string, enabled: boolean, expiresAt: string | null, createdAt: string | null, certificate: { fingerprintSha256: string, subjectCn: string, serialHex: string, notAfter: string, trustAnchor: { token: string, name: string | null, enabled: boolean } | null } | null }>, pagination: { totalRecords: number | null } } };

export type CreateDeviceCredentialMutationVariables = Exact<{
  request?: DeviceCredentialCreateRequest | null | undefined;
}>;


export type CreateDeviceCredentialMutation = { createDeviceCredential: { id: string, token: string, credentialType: string, credentialId: string, enabled: boolean, expiresAt: string | null, certificate: { fingerprintSha256: string, subjectCn: string, notAfter: string } | null } };

export type UpdateDeviceCredentialMutationVariables = Exact<{
  token: string;
  request: DeviceCredentialUpdateRequest;
}>;


export type UpdateDeviceCredentialMutation = { updateDeviceCredential: { id: string, token: string, credentialType: string, credentialId: string, enabled: boolean } };

export type DeleteDeviceCredentialMutationVariables = Exact<{
  token: string;
}>;


export type DeleteDeviceCredentialMutation = { deleteDeviceCredential: boolean };

export type CustomersQueryVariables = Exact<{
  criteria: CustomerSearchCriteria;
}>;


export type CustomersQuery = { customers: { results: Array<{ id: string, token: string, name: string | null, description: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, customerType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type CustomerByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type CustomerByTokenQuery = { customersByToken: Array<{ id: string, token: string, name: string | null, description: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, customerType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } }> };

export type CustomerNamesQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type CustomerNamesQuery = { customersByToken: Array<{ token: string, name: string | null }> };

export type CreateCustomerMutationVariables = Exact<{
  request?: CustomerCreateRequest | null | undefined;
}>;


export type CreateCustomerMutation = { createCustomer: { id: string, token: string, name: string | null, description: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, customerType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } } };

export type UpdateCustomerMutationVariables = Exact<{
  token: string;
  request: CustomerUpdateRequest;
  expectedUpdatedAt?: string | null | undefined;
}>;


export type UpdateCustomerMutation = { updateCustomer: { id: string, token: string, name: string | null, description: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, customerType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } } };

export type DeleteCustomerMutationVariables = Exact<{
  token: string;
}>;


export type DeleteCustomerMutation = { deleteCustomer: boolean };

export type CustomerTypesQueryVariables = Exact<{
  criteria: CustomerTypeSearchCriteria;
}>;


export type CustomerTypesQuery = { customerTypes: { results: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type CustomerTypeByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type CustomerTypeByTokenQuery = { customerTypesByToken: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null }> };

export type CreateCustomerTypeMutationVariables = Exact<{
  request?: CustomerTypeCreateRequest | null | undefined;
}>;


export type CreateCustomerTypeMutation = { createCustomerType: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null } };

export type UpdateCustomerTypeMutationVariables = Exact<{
  token: string;
  request: CustomerTypeUpdateRequest;
}>;


export type UpdateCustomerTypeMutation = { updateCustomerType: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null } };

export type DeleteCustomerTypeMutationVariables = Exact<{
  token: string;
}>;


export type DeleteCustomerTypeMutation = { deleteCustomerType: boolean };

export type DeviceConfigurationQueryVariables = Exact<{
  deviceToken: string;
}>;


export type DeviceConfigurationQuery = { deviceConfiguration: { pending: boolean, stale: boolean, undeclared: Array<string>, invalid: Array<string>, desired: { revision: number, digest: string, document: string, createdAt: string | null, actor: string } | null, reported: { revision: number | null, digest: string | null, status: string | null, errors: Array<string>, reportedAt: string | null, lastSyncAt: string | null } | null } | null };

export type DeviceConfigurationSummaryQueryVariables = Exact<{
  deviceToken: string;
}>;


export type DeviceConfigurationSummaryQuery = { deviceConfiguration: { pending: boolean, desired: { revision: number, createdAt: string | null } | null, reported: { status: string | null, reportedAt: string | null } | null } | null };

export type DeviceConfigurationRevisionsQueryVariables = Exact<{
  deviceToken: string;
  pagination: PaginationInput;
}>;


export type DeviceConfigurationRevisionsQuery = { deviceConfigurationRevisions: { results: Array<{ revision: number, digest: string, document: string, createdAt: string | null, actor: string }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type DeviceConfigurationDeclarationQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceConfigurationDeclarationQuery = { devicesByToken: Array<{ token: string, deviceType: { token: string, profile: { token: string, activeProfileVersion: { version: number, configurationDeclaration: Array<{ key: string, valueType: string, description: string | null }> } | null } | null } }> };

export type RestoreDeviceConfigurationMutationVariables = Exact<{
  deviceToken: string;
  revision: number;
}>;


export type RestoreDeviceConfigurationMutation = { restoreDeviceConfiguration: { desired: { revision: number } | null } };

export type CopyDeviceConfigurationMutationVariables = Exact<{
  fromDeviceToken: string;
  toDeviceToken: string;
  fromRevision?: number | null | undefined;
}>;


export type CopyDeviceConfigurationMutation = { copyDeviceConfiguration: { desired: { revision: number } | null } };

export type ProfileConfigurationDeclarationQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type ProfileConfigurationDeclarationQuery = { deviceProfilesByToken: Array<{ token: string, configurationDeclaration: Array<{ key: string, valueType: string, description: string | null }> }> };

export type SetDeviceProfileConfigurationDeclarationMutationVariables = Exact<{
  token: string;
  keys: Array<ConfigurationKeyInput> | ConfigurationKeyInput;
}>;


export type SetDeviceProfileConfigurationDeclarationMutation = { setDeviceProfileConfigurationDeclaration: { token: string, configurationDeclaration: Array<{ key: string, valueType: string, description: string | null }> } };

export type DevicesQueryVariables = Exact<{
  criteria: DeviceSearchCriteria;
}>;


export type DevicesQuery = { devices: { results: Array<{ id: string, token: string, name: string | null, description: string | null, externalId: string | null, metadata: string | null, createdAt: string | null, enabled: boolean, disabledAt: string | null, deviceType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type DeviceNamesQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceNamesQuery = { devicesByToken: Array<{ token: string, name: string | null }> };

export type DeviceByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceByTokenQuery = { devicesByToken: Array<{ id: string, token: string, name: string | null, description: string | null, externalId: string | null, metadata: string | null, createdAt: string | null, enabled: boolean, disabledAt: string | null, aliases: Array<{ scheme: string, value: string }> | null, gateway: { token: string, name: string | null } | null, deviceType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } }> };

export type DeviceInstalledPositionQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceInstalledPositionQuery = { devicesByToken: Array<{ installedPosition: { latitude: number, longitude: number } | null }> };

export type DeviceEsimQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceEsimQuery = { devicesByToken: Array<{ esim: { eid: string | null, iccid: string | null, activeProfile: string | null, connectivityProvider: string | null, source: EsimInventorySource, observedAt: string } | null }> };

export type SeedDeviceEsimMutationVariables = Exact<{
  request: DeviceEsimSeedRequest;
}>;


export type SeedDeviceEsimMutation = { seedDeviceEsim: boolean };

export type DeviceTokenQuarantineQueryVariables = Exact<{
  token: string;
}>;


export type DeviceTokenQuarantineQuery = { deviceTokenQuarantine: { quarantined: boolean } | null };

export type CreateDeviceMutationVariables = Exact<{
  request?: DeviceCreateRequest | null | undefined;
}>;


export type CreateDeviceMutation = { createDevice: { id: string, token: string, name: string | null, description: string | null, externalId: string | null, metadata: string | null, createdAt: string | null, enabled: boolean, disabledAt: string | null, deviceType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } } };

export type CreateDevicesMutationVariables = Exact<{
  request: DeviceBulkCreateRequest;
}>;


export type CreateDevicesMutation = { createDevices: Array<{ id: string, token: string, name: string | null }> };

export type ImportDevicesMutationVariables = Exact<{
  rows: Array<DeviceImportRow> | DeviceImportRow;
  mode: DeviceImportMode;
  dryRun: boolean;
}>;


export type ImportDevicesMutation = { importDevices: { dryRun: boolean, created: number, exists: number, conflict: number, invalid: number, refused: number, rows: Array<{ row: number, token: string, outcome: DeviceImportOutcome, code: string | null, message: string | null }> } };

export type UpdateDeviceMutationVariables = Exact<{
  token: string;
  request: DeviceUpdateRequest;
  breakGlassReason?: string | null | undefined;
}>;


export type UpdateDeviceMutation = { updateDevice: { id: string, token: string, name: string | null, description: string | null, externalId: string | null, metadata: string | null, createdAt: string | null, enabled: boolean, disabledAt: string | null, deviceType: { id: string, token: string, name: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null } } };

export type DeviceGatewayQueryVariables = Exact<{
  tokens: Array<string> | string;
  pagination: PaginationInput;
}>;


export type DeviceGatewayQuery = { devicesByToken: Array<{ token: string, gateway: { token: string, name: string | null, enabled: boolean } | null, children: { results: Array<{ token: string, name: string | null, enabled: boolean }>, pagination: { totalRecords: number | null } } }> };

export type AssignDeviceGatewayMutationVariables = Exact<{
  deviceToken: string;
  gatewayToken: string;
}>;


export type AssignDeviceGatewayMutation = { assignDeviceGateway: { token: string } };

export type ClearDeviceGatewayMutationVariables = Exact<{
  deviceToken: string;
}>;


export type ClearDeviceGatewayMutation = { clearDeviceGateway: { token: string } };

export type DeleteDeviceMutationVariables = Exact<{
  token: string;
}>;


export type DeleteDeviceMutation = { deleteDevice: boolean };

export type DeviceTypesQueryVariables = Exact<{
  criteria: DeviceTypeSearchCriteria;
}>;


export type DeviceTypesQuery = { deviceTypes: { results: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, manufacturer: string | null, model: string | null, metadata: string | null, createdAt: string | null, profile: { token: string, name: string | null, category: string | null } | null, maintenanceWindow: { token: string, name: string | null, timezone: string } | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type DeviceTypeByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceTypeByTokenQuery = { deviceTypesByToken: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, manufacturer: string | null, model: string | null, metadata: string | null, createdAt: string | null, profile: { token: string, name: string | null, category: string | null } | null, maintenanceWindow: { token: string, name: string | null, timezone: string } | null }> };

export type CreateDeviceTypeMutationVariables = Exact<{
  request?: DeviceTypeCreateRequest | null | undefined;
}>;


export type CreateDeviceTypeMutation = { createDeviceType: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, manufacturer: string | null, model: string | null, metadata: string | null, createdAt: string | null, profile: { token: string, name: string | null, category: string | null } | null, maintenanceWindow: { token: string, name: string | null, timezone: string } | null } };

export type UpdateDeviceTypeMutationVariables = Exact<{
  token: string;
  request: DeviceTypeUpdateRequest;
  breakGlassReason?: string | null | undefined;
}>;


export type UpdateDeviceTypeMutation = { updateDeviceType: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, manufacturer: string | null, model: string | null, metadata: string | null, createdAt: string | null, profile: { token: string, name: string | null, category: string | null } | null, maintenanceWindow: { token: string, name: string | null, timezone: string } | null } };

export type DeleteDeviceTypeMutationVariables = Exact<{
  token: string;
}>;


export type DeleteDeviceTypeMutation = { deleteDeviceType: boolean };

export type EntityGroupsQueryVariables = Exact<{
  criteria: EntityGroupSearchCriteria;
}>;


export type EntityGroupsQuery = { entityGroups: { results: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, memberType: string }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type EntityGroupByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type EntityGroupByTokenQuery = { entityGroupsByToken: Array<{ id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, memberType: string }> };

export type CreateEntityGroupMutationVariables = Exact<{
  request?: EntityGroupCreateRequest | null | undefined;
}>;


export type CreateEntityGroupMutation = { createEntityGroup: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, memberType: string } };

export type UpdateEntityGroupMutationVariables = Exact<{
  token: string;
  request: EntityGroupUpdateRequest;
  expectedUpdatedAt?: string | null | undefined;
}>;


export type UpdateEntityGroupMutation = { updateEntityGroup: { id: string, token: string, name: string | null, description: string | null, icon: string | null, backgroundColor: string | null, foregroundColor: string | null, borderColor: string | null, imageUrl: string | null, metadata: string | null, createdAt: string | null, updatedAt: string | null, memberType: string } };

export type DeleteEntityGroupMutationVariables = Exact<{
  token: string;
}>;


export type DeleteEntityGroupMutation = { deleteEntityGroup: boolean };

export type GroupAccessQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type GroupAccessQuery = { entityGroupsByToken: Array<{ token: string, memberType: string, membershipMode: string, activeVersion: number | null, accessScope: boolean }> };

export type SetEntityGroupAccessScopeMutationVariables = Exact<{
  token: string;
  enabled: boolean;
}>;


export type SetEntityGroupAccessScopeMutation = { setEntityGroupAccessScope: { token: string, memberType: string, membershipMode: string, activeVersion: number | null, accessScope: boolean } };

export type PublishEntityGroupMutationVariables = Exact<{
  token: string;
  expectedActiveVersion?: number | null | undefined;
}>;


export type PublishEntityGroupMutation = { publishEntityGroup: { version: number } };

export type AccessScopeGroupsQueryVariables = Exact<{
  criteria: EntityGroupSearchCriteria;
}>;


export type AccessScopeGroupsQuery = { entityGroups: { results: Array<{ token: string, name: string | null }> } };

export type GroupNamesQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type GroupNamesQuery = { entityGroupsByToken: Array<{ token: string, name: string | null }> };

export type DeviceGroupTargetsQueryVariables = Exact<{
  criteria: EntityGroupSearchCriteria;
}>;


export type DeviceGroupTargetsQuery = { entityGroups: { results: Array<{ token: string, name: string | null, membershipMode: string, activeVersion: number | null }>, pagination: { totalRecords: number | null } } };

export type DeviceProfilesQueryVariables = Exact<{
  criteria: DeviceProfileSearchCriteria;
}>;


export type DeviceProfilesQuery = { deviceProfiles: { results: Array<{ id: string, token: string, name: string | null, description: string | null, category: string | null, activeVersion: number | null, deviceTypeCount: number, metadata: string | null, createdAt: string | null, location: { expectedAccuracyMeters: number | null, expectedUpdateIntervalSeconds: number | null } | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type DeviceProfileByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceProfileByTokenQuery = { deviceProfilesByToken: Array<{ id: string, token: string, name: string | null, description: string | null, category: string | null, activeVersion: number | null, deviceTypeCount: number, metadata: string | null, createdAt: string | null, location: { expectedAccuracyMeters: number | null, expectedUpdateIntervalSeconds: number | null } | null }> };

export type DeviceProfilePublishedVocabularyQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceProfilePublishedVocabularyQuery = { deviceProfilesByToken: Array<{ activeProfileVersion: { version: number, metrics: Array<{ metricKey: string, dataType: string, unit: string | null, calculated: boolean }>, commands: Array<{ commandKey: string, name: string | null, description: string | null, parameterSchema: string | null, impact: string }> } | null }> };

export type CreateDeviceProfileMutationVariables = Exact<{
  request?: DeviceProfileCreateRequest | null | undefined;
}>;


export type CreateDeviceProfileMutation = { createDeviceProfile: { id: string, token: string, name: string | null, description: string | null, category: string | null, activeVersion: number | null, deviceTypeCount: number, metadata: string | null, createdAt: string | null, location: { expectedAccuracyMeters: number | null, expectedUpdateIntervalSeconds: number | null } | null } };

export type UpdateDeviceProfileMutationVariables = Exact<{
  token: string;
  request: DeviceProfileUpdateRequest;
}>;


export type UpdateDeviceProfileMutation = { updateDeviceProfile: { id: string, token: string, name: string | null, description: string | null, category: string | null, activeVersion: number | null, deviceTypeCount: number, metadata: string | null, createdAt: string | null, location: { expectedAccuracyMeters: number | null, expectedUpdateIntervalSeconds: number | null } | null } };

export type RenameDeviceProfileMutationVariables = Exact<{
  token: string;
  newToken: string;
}>;


export type RenameDeviceProfileMutation = { renameDeviceProfile: { id: string, token: string } };

export type DeleteDeviceProfileMutationVariables = Exact<{
  token: string;
}>;


export type DeleteDeviceProfileMutation = { deleteDeviceProfile: boolean };

export type DeviceProfileVersionsQueryVariables = Exact<{
  token: string;
}>;


export type DeviceProfileVersionsQuery = { deviceProfileVersions: Array<{ automationReviewToken: string | null, version: number, label: string | null, description: string | null, publishedAt: string, publishedBy: string | null }> };

export type DeviceProfileThingModelQueryVariables = Exact<{
  token: string;
  offset?: number | null | undefined;
}>;


export type DeviceProfileThingModelQuery = { deviceProfileVersions: Array<{ version: number, thingModel: string }> };

export type FacetValuesQueryVariables = Exact<{
  facet: DeviceFacet;
}>;


export type FacetValuesQuery = { facetValues: Array<string> };

export type PublishDeviceProfileMutationVariables = Exact<{
  token: string;
  label?: string | null | undefined;
  description?: string | null | undefined;
  automationReviewToken?: string | null | undefined;
}>;


export type PublishDeviceProfileMutation = { publishDeviceProfile: { version: number } };

export type RollbackDeviceProfileMutationVariables = Exact<{
  token: string;
  version: number;
  breakGlassReason?: string | null | undefined;
}>;


export type RollbackDeviceProfileMutation = { rollbackDeviceProfile: { token: string, activeVersion: number | null } };

export type MetricDefinitionsQueryVariables = Exact<{
  criteria: MetricDefinitionSearchCriteria;
}>;


export type MetricDefinitionsQuery = { metricDefinitions: { results: Array<{ id: string, token: string, name: string | null, description: string | null, metricKey: string, dataType: string, unit: string | null, minValue: number | null, maxValue: number | null, enum: string | null, descriptor: string | null, metadata: string | null, expression: string | null, calculated: boolean }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type CreateMetricDefinitionMutationVariables = Exact<{
  request?: MetricDefinitionCreateRequest | null | undefined;
}>;


export type CreateMetricDefinitionMutation = { createMetricDefinition: { id: string, token: string } };

export type UpdateMetricDefinitionMutationVariables = Exact<{
  token: string;
  request: MetricDefinitionUpdateRequest;
}>;


export type UpdateMetricDefinitionMutation = { updateMetricDefinition: { id: string, token: string } };

export type TestMetricFormulaQueryVariables = Exact<{
  profileToken: string;
  expression: string;
  dataType: string;
  metricKey?: string | null | undefined;
  minValue?: number | null | undefined;
  maxValue?: number | null | undefined;
  sample: Array<MetricValueInput> | MetricValueInput;
  constants?: Array<MetricValueInput> | MetricValueInput | null | undefined;
}>;


export type TestMetricFormulaQuery = { testMetricFormula: { compileError: string | null, value: string | null, skippedReason: string | null, inputs: Array<string>, chain: Array<string>, measuredInputs: Array<string>, constants: Array<string>, warnings: Array<string>, estimatedCost: number | null } };

export type DeleteMetricDefinitionMutationVariables = Exact<{
  token: string;
}>;


export type DeleteMetricDefinitionMutation = { deleteMetricDefinition: boolean };

export type CommandDefinitionsQueryVariables = Exact<{
  criteria: CommandDefinitionSearchCriteria;
}>;


export type CommandDefinitionsQuery = { commandDefinitions: { results: Array<{ id: string, token: string, name: string | null, description: string | null, commandKey: string, parameterSchema: string | null, impact: string, metadata: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type DeviceCommandVocabularyQueryVariables = Exact<{
  deviceToken: string;
}>;


export type DeviceCommandVocabularyQuery = { deviceCommandVocabulary: { constrained: boolean, commands: Array<{ commandKey: string, name: string | null, description: string | null, parameterSchema: string | null }> } | null };

export type DeviceLocationDeclarationQueryVariables = Exact<{
  deviceToken: string;
}>;


export type DeviceLocationDeclarationQuery = { deviceLocationDeclaration: { declared: boolean, declaration: { expectedAccuracyMeters: number | null, expectedUpdateIntervalSeconds: number | null } | null } | null };

export type DeviceMetricVocabularyQueryVariables = Exact<{
  deviceToken: string;
}>;


export type DeviceMetricVocabularyQuery = { deviceMetricVocabulary: { metrics: Array<{ metricKey: string, dataType: string, unit: string | null, minValue: number | null, maxValue: number | null, allowedValues: Array<string> | null, calculated: boolean }> } | null };

export type CreateCommandDefinitionMutationVariables = Exact<{
  request?: CommandDefinitionCreateRequest | null | undefined;
}>;


export type CreateCommandDefinitionMutation = { createCommandDefinition: { id: string, token: string } };

export type UpdateCommandDefinitionMutationVariables = Exact<{
  token: string;
  request: CommandDefinitionUpdateRequest;
}>;


export type UpdateCommandDefinitionMutation = { updateCommandDefinition: { id: string, token: string } };

export type DeleteCommandDefinitionMutationVariables = Exact<{
  token: string;
}>;


export type DeleteCommandDefinitionMutation = { deleteCommandDefinition: boolean };

export type DetectionRulesQueryVariables = Exact<{
  criteria: DetectionRuleSearchCriteria;
}>;


export type DetectionRulesQuery = { detectionRules: { results: Array<{ id: string, token: string, name: string | null, description: string | null, definition: string, authoringGraph: string | null, enabled: boolean, metadata: string | null, entityGroupToken: string | null, entityGroupVersion: number | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type ScopeGroupsQueryVariables = Exact<{
  criteria: EntityGroupSearchCriteria;
}>;


export type ScopeGroupsQuery = { entityGroups: { results: Array<{ token: string, name: string | null, memberType: string, activeVersion: number | null }>, pagination: { totalRecords: number | null } } };

export type EntityGroupVersionsQueryVariables = Exact<{
  token: string;
}>;


export type EntityGroupVersionsQuery = { entityGroupVersions: Array<{ version: number, selector: string, memberType: string, label: string | null }> };

export type CreateDetectionRuleMutationVariables = Exact<{
  request: DetectionRuleCreateRequest;
}>;


export type CreateDetectionRuleMutation = { createDetectionRule: { id: string, token: string } };

export type UpdateDetectionRuleMutationVariables = Exact<{
  token: string;
  request: DetectionRuleUpdateRequest;
}>;


export type UpdateDetectionRuleMutation = { updateDetectionRule: { id: string, token: string } };

export type DeleteDetectionRuleMutationVariables = Exact<{
  token: string;
}>;


export type DeleteDetectionRuleMutation = { deleteDetectionRule: boolean };

export type CalculatedMetricPlanQueryVariables = Exact<{
  profileToken: string;
  version?: number | null | undefined;
}>;


export type CalculatedMetricPlanQuery = { calculatedMetricPlan: { version: number, activeSince: string | null, calculated: Array<{ key: string, unit: string | null, expression: string, dataType: string, minValue: number | null, maxValue: number | null, newInVersion: boolean, changedSinceEarlier: boolean, nameSharedWithOtherProfiles: boolean, inputs: Array<string> | null, measuredInputs: Array<string> | null, constants: Array<string> | null }>, measured: Array<{ key: string, dataType: string }> } };

export type EntityAttributesQueryVariables = Exact<{
  criteria: EntityAttributeSearchCriteria;
}>;


export type EntityAttributesQuery = { entityAttributes: { results: Array<{ id: string, entityType: string, scope: string, attrKey: string, valueType: string, value: string | null, lastUpdated: string | null }>, pagination: { totalRecords: number | null } } };

export type SetEntityAttributeMutationVariables = Exact<{
  request: EntityAttributeSetRequest;
}>;


export type SetEntityAttributeMutation = { setEntityAttribute: { id: string, scope: string, attrKey: string, valueType: string, value: string | null } };

export type DeleteEntityAttributeMutationVariables = Exact<{
  entityType: string;
  entity: string;
  scope: string;
  attrKey: string;
}>;


export type DeleteEntityAttributeMutation = { deleteEntityAttribute: boolean };

export type ImportFacetValuesMutationVariables = Exact<{
  rows: Array<FacetValueImportRow> | FacetValueImportRow;
  dryRun: boolean;
}>;


export type ImportFacetValuesMutation = { importFacetValues: Array<{ row: number, memberType: string, token: string, key: string, outcome: string, code: string | null, message: string | null }> };

export type FacetKeysQueryVariables = Exact<{
  criteria: FacetKeySearchCriteria;
}>;


export type FacetKeysQuery = { facetKeys: { results: Array<{ id: string, memberType: string, key: string, valueType: string, source: string, values: Array<string> | null, label: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type SetFacetKeyMutationVariables = Exact<{
  request: FacetKeySetRequest;
}>;


export type SetFacetKeyMutation = { setFacetKey: { memberType: string, key: string } };

export type DeleteFacetKeyMutationVariables = Exact<{
  memberType: string;
  key: string;
}>;


export type DeleteFacetKeyMutation = { deleteFacetKey: boolean };

export type GeoFencesQueryVariables = Exact<{
  criteria: GeoFenceSearchCriteria;
}>;


export type GeoFencesQuery = { geoFences: { results: Array<{ id: string, token: string, name: string | null, description: string | null, geometry: string, kind: string, metadata: string | null, createdAt: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type GeoFenceByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type GeoFenceByTokenQuery = { geoFencesByToken: Array<{ id: string, token: string, name: string | null, description: string | null, geometry: string, kind: string, metadata: string | null, createdAt: string | null }> };

export type CreateGeoFenceMutationVariables = Exact<{
  request: GeoFenceCreateRequest;
}>;


export type CreateGeoFenceMutation = { createGeoFence: { id: string, token: string, name: string | null, description: string | null, geometry: string, kind: string, metadata: string | null, createdAt: string | null } };

export type UpdateGeoFenceMutationVariables = Exact<{
  token: string;
  request: GeoFenceUpdateRequest;
}>;


export type UpdateGeoFenceMutation = { updateGeoFence: { id: string, token: string, name: string | null, description: string | null, geometry: string, kind: string, metadata: string | null, createdAt: string | null } };

export type DeleteGeoFenceMutationVariables = Exact<{
  token: string;
}>;


export type DeleteGeoFenceMutation = { deleteGeoFence: boolean };

export type CurrentFenceSetVersionQueryVariables = Exact<{ [key: string]: never; }>;


export type CurrentFenceSetVersionQuery = { currentFenceSetVersion: number };

export type GeoFenceSetSnapshotQueryVariables = Exact<{
  version: number;
  pagination: PaginationInput;
}>;


export type GeoFenceSetSnapshotQuery = { geoFenceSetSnapshot: { version: number, fences: { results: Array<{ token: string, geometry: string }>, pagination: { totalRecords: number | null } } } };

export type IntegrationsQueryVariables = Exact<{
  criteria: IntegrationSearchCriteria;
}>;


export type IntegrationsQuery = { integrations: { results: Array<{ id: string, token: string, name: string | null, description: string | null, type: string, enabled: boolean, identity: string, generic: string | null, linkMetrics: boolean, tokenIssuedAt: string, undecodedCount: number, lastUndecodedAt: string | null, lastUndecodedSample: string | null, lastAuthFailureAt: string | null, createdAt: string | null, updatedAt: string | null, deviceTypes: Array<{ id: string, token: string, name: string | null }> }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type IntegrationByTokenQueryVariables = Exact<{
  token: string;
}>;


export type IntegrationByTokenQuery = { integration: { id: string, token: string, name: string | null, description: string | null, type: string, enabled: boolean, identity: string, generic: string | null, linkMetrics: boolean, tokenIssuedAt: string, undecodedCount: number, lastUndecodedAt: string | null, lastUndecodedSample: string | null, lastAuthFailureAt: string | null, createdAt: string | null, updatedAt: string | null, deviceTypes: Array<{ id: string, token: string, name: string | null }> } | null };

export type CreateIntegrationMutationVariables = Exact<{
  request: IntegrationCreateRequest;
}>;


export type CreateIntegrationMutation = { createIntegration: { issuedToken: string, integration: { id: string, token: string, name: string | null, description: string | null, type: string, enabled: boolean, identity: string, generic: string | null, linkMetrics: boolean, tokenIssuedAt: string, undecodedCount: number, lastUndecodedAt: string | null, lastUndecodedSample: string | null, lastAuthFailureAt: string | null, createdAt: string | null, updatedAt: string | null, deviceTypes: Array<{ id: string, token: string, name: string | null }> } } };

export type RotateIntegrationTokenMutationVariables = Exact<{
  token: string;
}>;


export type RotateIntegrationTokenMutation = { rotateIntegrationToken: { issuedToken: string, integration: { id: string, token: string, name: string | null, description: string | null, type: string, enabled: boolean, identity: string, generic: string | null, linkMetrics: boolean, tokenIssuedAt: string, undecodedCount: number, lastUndecodedAt: string | null, lastUndecodedSample: string | null, lastAuthFailureAt: string | null, createdAt: string | null, updatedAt: string | null, deviceTypes: Array<{ id: string, token: string, name: string | null }> } } };

export type UpdateIntegrationMutationVariables = Exact<{
  token: string;
  request: IntegrationUpdateRequest;
}>;


export type UpdateIntegrationMutation = { updateIntegration: { id: string, token: string, name: string | null, description: string | null, type: string, enabled: boolean, identity: string, generic: string | null, linkMetrics: boolean, tokenIssuedAt: string, undecodedCount: number, lastUndecodedAt: string | null, lastUndecodedSample: string | null, lastAuthFailureAt: string | null, createdAt: string | null, updatedAt: string | null, deviceTypes: Array<{ id: string, token: string, name: string | null }> } };

export type DeleteIntegrationMutationVariables = Exact<{
  token: string;
}>;


export type DeleteIntegrationMutation = { deleteIntegration: boolean };

export type UnregisteredIntegrationDevicesQueryVariables = Exact<{
  criteria: UnregisteredIntegrationDeviceSearchCriteria;
}>;


export type UnregisteredIntegrationDevicesQuery = { unregisteredIntegrationDevices: { results: Array<{ id: string, integration: string, scheme: string, value: string, firstSeen: string, lastSeen: string, count: number }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type ClearUnregisteredIntegrationDevicesMutationVariables = Exact<{
  integration: string;
}>;


export type ClearUnregisteredIntegrationDevicesMutation = { clearUnregisteredIntegrationDevices: number };

export type MaintenanceWindowsQueryVariables = Exact<{
  criteria: MaintenanceWindowSearchCriteria;
}>;


export type MaintenanceWindowsQuery = { maintenanceWindows: { results: Array<{ id: string, token: string, name: string | null, description: string | null, timezone: string, slots: string, metadata: string | null, createdAt: string | null, updatedAt: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type MaintenanceWindowByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type MaintenanceWindowByTokenQuery = { maintenanceWindowsByToken: Array<{ id: string, token: string, name: string | null, description: string | null, timezone: string, slots: string, metadata: string | null, createdAt: string | null, updatedAt: string | null }> };

export type CreateMaintenanceWindowMutationVariables = Exact<{
  request: MaintenanceWindowCreateRequest;
}>;


export type CreateMaintenanceWindowMutation = { createMaintenanceWindow: { id: string, token: string, name: string | null, description: string | null, timezone: string, slots: string, metadata: string | null, createdAt: string | null, updatedAt: string | null } };

export type UpdateMaintenanceWindowMutationVariables = Exact<{
  token: string;
  request: MaintenanceWindowUpdateRequest;
}>;


export type UpdateMaintenanceWindowMutation = { updateMaintenanceWindow: { id: string, token: string, name: string | null, description: string | null, timezone: string, slots: string, metadata: string | null, createdAt: string | null, updatedAt: string | null } };

export type DeleteMaintenanceWindowMutationVariables = Exact<{
  token: string;
}>;


export type DeleteMaintenanceWindowMutation = { deleteMaintenanceWindow: boolean };

export type MaintenanceWindowOpeningQueryVariables = Exact<{
  token: string;
  at?: string | null | undefined;
}>;


export type MaintenanceWindowOpeningQuery = { maintenanceWindowOpening: { found: boolean, openNow: boolean, dispatchAfter: string, closes: string } };

export type ProfileDecoderQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type ProfileDecoderQuery = { deviceProfilesByToken: Array<{ token: string, decoder: { kind: PayloadDecoderKind, envVersion: number, input: PayloadDecoderInput, document: string, maxReadings: number, estimatedCost: number } | null, activeProfileVersion: { version: number, decoder: { kind: PayloadDecoderKind, envVersion: number, input: PayloadDecoderInput, document: string, maxReadings: number, estimatedCost: number } | null } | null }> };

export type SetDeviceProfileDecoderMutationVariables = Exact<{
  profileToken: string;
  document: string;
}>;


export type SetDeviceProfileDecoderMutation = { setDeviceProfileDecoder: { token: string, decoder: { kind: PayloadDecoderKind, envVersion: number, input: PayloadDecoderInput, document: string, maxReadings: number, estimatedCost: number } | null } };

export type ClearDeviceProfileDecoderMutationVariables = Exact<{
  profileToken: string;
}>;


export type ClearDeviceProfileDecoderMutation = { clearDeviceProfileDecoder: { token: string } };

export type TestPayloadDecoderQueryVariables = Exact<{
  input: PayloadDecoderTestInput;
}>;


export type TestPayloadDecoderQuery = { testPayloadDecoder: { ok: boolean, ignored: boolean, section: string | null, cost: number, uplinks: number, readings: Array<{ key: string, value: string }>, skipped: Array<{ key: string, reason: string }>, error: { reason: string, path: string, message: string, offset: number | null } | null, vectors: Array<{ name: string, ok: boolean, error: string | null, cost: number }> } };

export type PayloadDecoderFunctionsQueryVariables = Exact<{ [key: string]: never; }>;


export type PayloadDecoderFunctionsQuery = { payloadDecoderFunctions: Array<{ name: string, signature: string, description: string }> };

export type PayloadDecoderHealthQueryVariables = Exact<{
  profileToken: string;
  minutes?: number | null | undefined;
}>;


export type PayloadDecoderHealthQuery = { payloadDecoderHealth: { decoded: number, ignored: number, failed: number, suppressed: number } };

export type PayloadDecoderSamplesQueryVariables = Exact<{
  profileToken: string;
}>;


export type PayloadDecoderSamplesQuery = { payloadDecoderSamples: Array<{ id: string, profileVersion: number, createdAt: string, deviceToken: string, reason: string, error: string }> };

export type ProvisioningProfilesQueryVariables = Exact<{
  criteria: ProvisioningProfileSearchCriteria;
}>;


export type ProvisioningProfilesQuery = { provisioningProfiles: { results: Array<{ id: string, token: string, name: string | null, description: string | null, provisionKey: string, strategy: string, credentialType: string, enabled: boolean, expiresAt: string | null, maxDevices: number | null, provisionedDeviceCount: number, secretIssued: boolean, createdAt: string | null, updatedAt: string | null, deviceType: { id: string, token: string, name: string | null }, trustAnchor: { token: string, name: string | null } | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type ProvisioningProfileByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type ProvisioningProfileByTokenQuery = { provisioningProfilesByToken: Array<{ id: string, token: string, name: string | null, description: string | null, provisionKey: string, strategy: string, credentialType: string, enabled: boolean, expiresAt: string | null, maxDevices: number | null, provisionedDeviceCount: number, secretIssued: boolean, x509RenewalEnabled: boolean, x509RenewalGraceSeconds: number, x509RetireOnFirstUse: boolean, createdAt: string | null, updatedAt: string | null, deviceType: { id: string, token: string, name: string | null }, trustAnchor: { token: string, name: string | null } | null }> };

export type SetProvisioningProfileRenewalMutationVariables = Exact<{
  token: string;
  input: X509RenewalPolicyInput;
}>;


export type SetProvisioningProfileRenewalMutation = { setProvisioningProfileRenewal: { x509RenewalEnabled: boolean, x509RenewalGraceSeconds: number, x509RetireOnFirstUse: boolean } };

export type CreateProvisioningProfileMutationVariables = Exact<{
  request?: ProvisioningProfileCreateRequest | null | undefined;
}>;


export type CreateProvisioningProfileMutation = { createProvisioningProfile: { issuedSecret: string | null, profile: { id: string, token: string, name: string | null, description: string | null, provisionKey: string, strategy: string, credentialType: string, enabled: boolean, expiresAt: string | null, maxDevices: number | null, provisionedDeviceCount: number, secretIssued: boolean, createdAt: string | null, updatedAt: string | null, deviceType: { id: string, token: string, name: string | null }, trustAnchor: { token: string, name: string | null } | null } } };

export type RotateProvisioningProfileSecretMutationVariables = Exact<{
  token: string;
}>;


export type RotateProvisioningProfileSecretMutation = { rotateProvisioningProfileSecret: { issuedSecret: string | null, profile: { id: string, token: string, name: string | null, description: string | null, provisionKey: string, strategy: string, credentialType: string, enabled: boolean, expiresAt: string | null, maxDevices: number | null, provisionedDeviceCount: number, secretIssued: boolean, createdAt: string | null, updatedAt: string | null, deviceType: { id: string, token: string, name: string | null }, trustAnchor: { token: string, name: string | null } | null } } };

export type UpdateProvisioningProfileMutationVariables = Exact<{
  token: string;
  request: ProvisioningProfileUpdateRequest;
}>;


export type UpdateProvisioningProfileMutation = { updateProvisioningProfile: { id: string, token: string, name: string | null, description: string | null, provisionKey: string, strategy: string, credentialType: string, enabled: boolean, expiresAt: string | null, maxDevices: number | null, provisionedDeviceCount: number, secretIssued: boolean, createdAt: string | null, updatedAt: string | null, deviceType: { id: string, token: string, name: string | null }, trustAnchor: { token: string, name: string | null } | null } };

export type DeleteProvisioningProfileMutationVariables = Exact<{
  token: string;
}>;


export type DeleteProvisioningProfileMutation = { deleteProvisioningProfile: boolean };

export type RevokeProvisionedDevicesMutationVariables = Exact<{
  profileToken: string;
}>;


export type RevokeProvisionedDevicesMutation = { revokeProvisionedDevices: number };

export type ResetDeviceProvisioningMutationVariables = Exact<{
  deviceToken: string;
}>;


export type ResetDeviceProvisioningMutation = { resetDeviceProvisioning: number };

export type EarmarkedDeviceCountQueryVariables = Exact<{
  profile: string;
}>;


export type EarmarkedDeviceCountQuery = { devices: { pagination: { totalRecords: number | null } } };

export type DeviceProvisioningQueryVariables = Exact<{
  tokens: Array<string> | string;
  device: string;
}>;


export type DeviceProvisioningQuery = { devicesByToken: Array<{ token: string, expectedProvisioningProfile: { token: string, name: string | null } | null }>, deviceCredentials: { results: Array<{ token: string, enabled: boolean, provisioningProfile: { token: string, name: string | null } | null }> } };

export type DeviceEarmarksQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceEarmarksQuery = { devicesByToken: Array<{ token: string, expectedProvisioningProfile: { token: string, name: string | null } | null }> };

export type EntityRelationshipsQueryVariables = Exact<{
  criteria: EntityRelationshipSearchCriteria;
}>;


export type EntityRelationshipsQuery = { entityRelationships: { results: Array<{ id: string, token: string, sourceType: string, targetType: string, source:
        | { id: string, token: string }
        | { id: string, token: string }
        | { id: string, token: string }
        | { id: string, token: string }
        | { id: string, token: string }
      , target:
        | { id: string, token: string }
        | { id: string, token: string }
        | { id: string, token: string }
        | { id: string, token: string }
        | { id: string, token: string }
       }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type CreateEntityRelationshipsMutationVariables = Exact<{
  requests: Array<EntityRelationshipCreateRequest> | EntityRelationshipCreateRequest;
}>;


export type CreateEntityRelationshipsMutation = { createEntityRelationships: Array<{ id: string, token: string }> };

export type RemoveEntityRelationshipsMutationVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type RemoveEntityRelationshipsMutation = { removeEntityRelationships: boolean };

export type DeviceReplacementsQueryVariables = Exact<{
  criteria: DeviceReplacementSearchCriteria;
}>;


export type DeviceReplacementsQuery = { deviceReplacements: { results: Array<{ id: string, occurredTime: string, actor: string, reason: string | null, unitIdentifier: string | null, retiredCredentialTokens: Array<string>, newCredentialToken: string, newCredentialType: string, device: { id: string, token: string } }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type ReplaceDeviceMutationVariables = Exact<{
  request: DeviceReplaceRequest;
}>;


export type ReplaceDeviceMutation = { replaceDevice: { retiredCredentialTokens: Array<string>, sessionsEnded: boolean, device: { id: string, token: string }, replacement: { id: string, occurredTime: string, actor: string, reason: string | null, unitIdentifier: string | null }, newCredential: { id: string, token: string, credentialType: string, credentialId: string } } };

export type ReplaceDevicePreviousMutationVariables = Exact<{
  request: DeviceReplaceRequest;
}>;


export type ReplaceDevicePreviousMutation = { replaceDevice: { retiredCredentialTokens: Array<string>, device: { id: string, token: string }, replacement: { id: string, occurredTime: string, actor: string, reason: string | null, unitIdentifier: string | null }, newCredential: { id: string, token: string, credentialType: string, credentialId: string } } };

export type DeviceTrustAnchorsQueryVariables = Exact<{
  criteria: DeviceTrustAnchorSearchCriteria;
}>;


export type DeviceTrustAnchorsQuery = { deviceTrustAnchors: { results: Array<{ id: string, token: string, name: string | null, description: string | null, certificatePem: string, fingerprintSha256: string, subject: string, issuer: string, notBefore: string, notAfter: string, enabled: boolean, credentialCount: number, profileCount: number, createdAt: string | null, updatedAt: string | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type DeviceTrustAnchorByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type DeviceTrustAnchorByTokenQuery = { deviceTrustAnchorsByToken: Array<{ id: string, token: string, name: string | null, description: string | null, certificatePem: string, fingerprintSha256: string, subject: string, issuer: string, notBefore: string, notAfter: string, enabled: boolean, credentialCount: number, profileCount: number, createdAt: string | null, updatedAt: string | null }> };

export type CreateDeviceTrustAnchorMutationVariables = Exact<{
  request: DeviceTrustAnchorCreateRequest;
}>;


export type CreateDeviceTrustAnchorMutation = { createDeviceTrustAnchor: { id: string, token: string, name: string | null, fingerprintSha256: string, subject: string, notAfter: string, enabled: boolean } };

export type SetDeviceTrustAnchorEnabledMutationVariables = Exact<{
  token: string;
  request: DeviceTrustAnchorUpdateRequest;
}>;


export type SetDeviceTrustAnchorEnabledMutation = { updateDeviceTrustAnchor: { id: string, token: string, enabled: boolean } };

export type DeleteDeviceTrustAnchorMutationVariables = Exact<{
  token: string;
}>;


export type DeleteDeviceTrustAnchorMutation = { deleteDeviceTrustAnchor: boolean };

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
export const BulkChangeDetailFieldsFragmentDoc = new TypedDocumentString(`
    fragment BulkChangeDetailFields on BulkChange {
  token
  name
  kind
  dispatch
  evidence
  createdAt
  initiator
  targetKind
  targetCount
  executor
  pauseReason
  holdCode
  holdSince
  lastProgressAt
  lastErrorCode
  reversalOf {
    token
  }
  safety {
    effectivePostsPerSecond
    effectiveFailureThreshold
    effectiveAmbiguityThreshold
  }
  contractVersion
  contractDigest
  progress {
    planned
    posted
    refused
    skipped
    cancelled
    confirmed
    serverApplied
    failed
    superseded
    ambiguous
    resolved
    awaitingEvidence
  }
}
    `, {"fragmentName":"BulkChangeDetailFields"}) as unknown as TypedDocumentString<BulkChangeDetailFieldsFragment, unknown>;
export const AgentProposalsDocument = new TypedDocumentString(`
    query AgentProposals($criteria: AgentProposalSearchCriteria!) {
  agentProposals(criteria: $criteria) {
    results {
      token
      kind
      state
      payload
      targets
      digest
      impact
      targetCount
      proposerPrincipal
      proposerClient
      clientAttested
      rationale
      policyVersion
      requiredApprovals
      approvals {
        principal
        approvedAt
      }
      reasons
      createdAt
      expiresAt
      decidedAt
      decidedBy
      note
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AgentProposalsQuery, AgentProposalsQueryVariables>;
export const AgentProposalDetailDocument = new TypedDocumentString(`
    query AgentProposalDetail($token: String!) {
  agentProposal(token: $token) {
    token
    kind
    state
    payload
    targets
    digest
    impact
    targetCount
    proposerPrincipal
    proposerClient
    clientAttested
    rationale
    policyVersion
    requiredApprovals
    approvals {
      principal
      approvedAt
    }
    reasons
    createdAt
    expiresAt
    decidedAt
    decidedBy
    note
  }
}
    `) as unknown as TypedDocumentString<AgentProposalDetailQuery, AgentProposalDetailQueryVariables>;
export const ApproveAgentProposalDocument = new TypedDocumentString(`
    mutation ApproveAgentProposal($token: String!, $digest: String!) {
  approveAgentProposal(token: $token, digest: $digest) {
    token
    state
    reasons
  }
}
    `) as unknown as TypedDocumentString<ApproveAgentProposalMutation, ApproveAgentProposalMutationVariables>;
export const RejectAgentProposalDocument = new TypedDocumentString(`
    mutation RejectAgentProposal($token: String!, $note: String) {
  rejectAgentProposal(token: $token, note: $note) {
    token
  }
}
    `) as unknown as TypedDocumentString<RejectAgentProposalMutation, RejectAgentProposalMutationVariables>;
export const AlarmsDocument = new TypedDocumentString(`
    query Alarms($criteria: AlarmSearchCriteria!) {
  alarms(criteria: $criteria) {
    results {
      id
      token
      originatorType
      originatorId
      originatorToken
      alarmKey
      metricKey
      state
      acknowledged
      severity
      raisedTime
      clearedTime
      acknowledgedTime
      acknowledgedBy
      lastValue
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AlarmsQuery, AlarmsQueryVariables>;
export const AlarmsNamedDocument = new TypedDocumentString(`
    query AlarmsNamed($criteria: AlarmSearchCriteria!) {
  alarms(criteria: $criteria) {
    results {
      id
      token
      originatorType
      originatorId
      originatorToken
      alarmKey
      alarmName
      originatorName
      metricKey
      state
      acknowledged
      acknowledgedTime
      clearedTime
      severity
      raisedTime
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AlarmsNamedQuery, AlarmsNamedQueryVariables>;
export const AlarmNamesDocument = new TypedDocumentString(`
    query AlarmNames($tokens: [String!]!) {
  alarmsByToken(tokens: $tokens) {
    token
    alarmName
    originatorName
  }
}
    `) as unknown as TypedDocumentString<AlarmNamesQuery, AlarmNamesQueryVariables>;
export const AcknowledgeAlarmDocument = new TypedDocumentString(`
    mutation AcknowledgeAlarm($token: String!) {
  acknowledgeAlarm(token: $token) {
    id
  }
}
    `) as unknown as TypedDocumentString<AcknowledgeAlarmMutation, AcknowledgeAlarmMutationVariables>;
export const AcknowledgeAlarmsDocument = new TypedDocumentString(`
    mutation AcknowledgeAlarms($tokens: [String!]!) {
  acknowledgeAlarms(tokens: $tokens) {
    acknowledged {
      token
    }
    refusals {
      token
      code
      reason
    }
  }
}
    `) as unknown as TypedDocumentString<AcknowledgeAlarmsMutation, AcknowledgeAlarmsMutationVariables>;
export const ClearAlarmDocument = new TypedDocumentString(`
    mutation ClearAlarm($token: String!) {
  clearAlarm(token: $token) {
    id
  }
}
    `) as unknown as TypedDocumentString<ClearAlarmMutation, ClearAlarmMutationVariables>;
export const AlarmStreamDocument = new TypedDocumentString(`
    subscription AlarmStream($originatorType: String, $originatorToken: String, $state: String, $severity: String, $alarmKey: String) {
  alarmStream(
    originatorType: $originatorType
    originatorToken: $originatorToken
    state: $state
    severity: $severity
    alarmKey: $alarmKey
  ) {
    eventType
    alarmToken
    originatorType
    originatorId
    originatorToken
    alarmKey
    metricKey
    state
    severity
    previousSeverity
    acknowledged
    acknowledgedBy
    lastValue
    raisedTime
    occurredTime
  }
}
    `) as unknown as TypedDocumentString<AlarmStreamSubscription, AlarmStreamSubscriptionVariables>;
export const AreasDocument = new TypedDocumentString(`
    query Areas($criteria: AreaSearchCriteria!) {
  areas(criteria: $criteria) {
    results {
      id
      token
      name
      description
      metadata
      createdAt
      updatedAt
      areaType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AreasQuery, AreasQueryVariables>;
export const AreaByTokenDocument = new TypedDocumentString(`
    query AreaByToken($tokens: [String!]!) {
  areasByToken(tokens: $tokens) {
    id
    token
    name
    description
    metadata
    createdAt
    updatedAt
    areaType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<AreaByTokenQuery, AreaByTokenQueryVariables>;
export const CreateAreaDocument = new TypedDocumentString(`
    mutation CreateArea($request: AreaCreateRequest) {
  createArea(request: $request) {
    id
    token
    name
    description
    metadata
    createdAt
    updatedAt
    areaType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<CreateAreaMutation, CreateAreaMutationVariables>;
export const UpdateAreaDocument = new TypedDocumentString(`
    mutation UpdateArea($token: String!, $request: AreaUpdateRequest!, $expectedUpdatedAt: String) {
  updateArea(
    token: $token
    request: $request
    expectedUpdatedAt: $expectedUpdatedAt
  ) {
    id
    token
    name
    description
    metadata
    createdAt
    updatedAt
    areaType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<UpdateAreaMutation, UpdateAreaMutationVariables>;
export const DeleteAreaDocument = new TypedDocumentString(`
    mutation DeleteArea($token: String!) {
  deleteArea(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteAreaMutation, DeleteAreaMutationVariables>;
export const AreaTypesDocument = new TypedDocumentString(`
    query AreaTypes($criteria: AreaTypeSearchCriteria!) {
  areaTypes(criteria: $criteria) {
    results {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      createdAt
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AreaTypesQuery, AreaTypesQueryVariables>;
export const AreaTypeByTokenDocument = new TypedDocumentString(`
    query AreaTypeByToken($tokens: [String!]!) {
  areaTypesByToken(tokens: $tokens) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    createdAt
  }
}
    `) as unknown as TypedDocumentString<AreaTypeByTokenQuery, AreaTypeByTokenQueryVariables>;
export const CreateAreaTypeDocument = new TypedDocumentString(`
    mutation CreateAreaType($request: AreaTypeCreateRequest) {
  createAreaType(request: $request) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    createdAt
  }
}
    `) as unknown as TypedDocumentString<CreateAreaTypeMutation, CreateAreaTypeMutationVariables>;
export const UpdateAreaTypeDocument = new TypedDocumentString(`
    mutation UpdateAreaType($token: String!, $request: AreaTypeUpdateRequest!) {
  updateAreaType(token: $token, request: $request) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    createdAt
  }
}
    `) as unknown as TypedDocumentString<UpdateAreaTypeMutation, UpdateAreaTypeMutationVariables>;
export const DeleteAreaTypeDocument = new TypedDocumentString(`
    mutation DeleteAreaType($token: String!) {
  deleteAreaType(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteAreaTypeMutation, DeleteAreaTypeMutationVariables>;
export const AssetsDocument = new TypedDocumentString(`
    query Assets($criteria: AssetSearchCriteria!) {
  assets(criteria: $criteria) {
    results {
      id
      token
      name
      description
      metadata
      properties
      createdAt
      updatedAt
      assetType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AssetsQuery, AssetsQueryVariables>;
export const AssetByTokenDocument = new TypedDocumentString(`
    query AssetByToken($tokens: [String!]!) {
  assetsByToken(tokens: $tokens) {
    id
    token
    name
    description
    metadata
    properties
    createdAt
    updatedAt
    assetType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<AssetByTokenQuery, AssetByTokenQueryVariables>;
export const CreateAssetDocument = new TypedDocumentString(`
    mutation CreateAsset($request: AssetCreateRequest) {
  createAsset(request: $request) {
    id
    token
    name
    description
    metadata
    properties
    createdAt
    updatedAt
    assetType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<CreateAssetMutation, CreateAssetMutationVariables>;
export const UpdateAssetDocument = new TypedDocumentString(`
    mutation UpdateAsset($token: String!, $request: AssetUpdateRequest!, $expectedUpdatedAt: String) {
  updateAsset(
    token: $token
    request: $request
    expectedUpdatedAt: $expectedUpdatedAt
  ) {
    id
    token
    name
    description
    metadata
    properties
    createdAt
    updatedAt
    assetType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<UpdateAssetMutation, UpdateAssetMutationVariables>;
export const DeleteAssetDocument = new TypedDocumentString(`
    mutation DeleteAsset($token: String!) {
  deleteAsset(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteAssetMutation, DeleteAssetMutationVariables>;
export const AssetTypesDocument = new TypedDocumentString(`
    query AssetTypes($criteria: AssetTypeSearchCriteria!) {
  assetTypes(criteria: $criteria) {
    results {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      propertySchema
      activeVersion
      createdAt
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AssetTypesQuery, AssetTypesQueryVariables>;
export const AssetTypeByTokenDocument = new TypedDocumentString(`
    query AssetTypeByToken($tokens: [String!]!) {
  assetTypesByToken(tokens: $tokens) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    propertySchema
    activeVersion
    createdAt
  }
}
    `) as unknown as TypedDocumentString<AssetTypeByTokenQuery, AssetTypeByTokenQueryVariables>;
export const CreateAssetTypeDocument = new TypedDocumentString(`
    mutation CreateAssetType($request: AssetTypeCreateRequest) {
  createAssetType(request: $request) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    propertySchema
    activeVersion
    createdAt
  }
}
    `) as unknown as TypedDocumentString<CreateAssetTypeMutation, CreateAssetTypeMutationVariables>;
export const UpdateAssetTypeDocument = new TypedDocumentString(`
    mutation UpdateAssetType($token: String!, $request: AssetTypeUpdateRequest!) {
  updateAssetType(token: $token, request: $request) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    propertySchema
    activeVersion
    createdAt
  }
}
    `) as unknown as TypedDocumentString<UpdateAssetTypeMutation, UpdateAssetTypeMutationVariables>;
export const DeleteAssetTypeDocument = new TypedDocumentString(`
    mutation DeleteAssetType($token: String!) {
  deleteAssetType(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteAssetTypeMutation, DeleteAssetTypeMutationVariables>;
export const AssetParentDocument = new TypedDocumentString(`
    query AssetParent($token: String!) {
  assetParent(token: $token) {
    id
    token
    name
  }
}
    `) as unknown as TypedDocumentString<AssetParentQuery, AssetParentQueryVariables>;
export const AssetAncestorsDocument = new TypedDocumentString(`
    query AssetAncestors($token: String!) {
  assetAncestors(token: $token) {
    id
    token
    name
  }
}
    `) as unknown as TypedDocumentString<AssetAncestorsQuery, AssetAncestorsQueryVariables>;
export const AssetChildrenDocument = new TypedDocumentString(`
    query AssetChildren($parentToken: String, $pagination: PaginationInput!) {
  assetChildren(parentToken: $parentToken, pagination: $pagination) {
    results {
      id
      token
      name
      assetType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AssetChildrenQuery, AssetChildrenQueryVariables>;
export const SetAssetParentDocument = new TypedDocumentString(`
    mutation SetAssetParent($childToken: String!, $parentToken: String!) {
  setAssetParent(childToken: $childToken, parentToken: $parentToken) {
    id
    token
  }
}
    `) as unknown as TypedDocumentString<SetAssetParentMutation, SetAssetParentMutationVariables>;
export const ClearAssetParentDocument = new TypedDocumentString(`
    mutation ClearAssetParent($childToken: String!) {
  clearAssetParent(childToken: $childToken)
}
    `) as unknown as TypedDocumentString<ClearAssetParentMutation, ClearAssetParentMutationVariables>;
export const AssetTypeVersionsDocument = new TypedDocumentString(`
    query AssetTypeVersions($token: String!) {
  assetTypeVersions(token: $token) {
    version
    label
    description
    publishedAt
    publishedBy
    propertySchema
  }
}
    `) as unknown as TypedDocumentString<AssetTypeVersionsQuery, AssetTypeVersionsQueryVariables>;
export const ActiveAssetTypeVersionDocument = new TypedDocumentString(`
    query ActiveAssetTypeVersion($token: String!) {
  activeAssetTypeVersion(token: $token) {
    version
    label
    publishedAt
    propertySchema
  }
}
    `) as unknown as TypedDocumentString<ActiveAssetTypeVersionQuery, ActiveAssetTypeVersionQueryVariables>;
export const PublishAssetTypeDocument = new TypedDocumentString(`
    mutation PublishAssetType($token: String!, $label: String, $description: String) {
  publishAssetType(token: $token, label: $label, description: $description) {
    version
  }
}
    `) as unknown as TypedDocumentString<PublishAssetTypeMutation, PublishAssetTypeMutationVariables>;
export const RollbackAssetTypeDocument = new TypedDocumentString(`
    mutation RollbackAssetType($token: String!, $version: Int!) {
  rollbackAssetType(token: $token, version: $version) {
    token
    activeVersion
  }
}
    `) as unknown as TypedDocumentString<RollbackAssetTypeMutation, RollbackAssetTypeMutationVariables>;
export const AuditEventsDocument = new TypedDocumentString(`
    query AuditEvents($criteria: AuditEventSearchCriteria!) {
  auditEvents(criteria: $criteria) {
    results {
      id
      occurredTime
      category
      actor
      operation
      tableName
      entityPk
      entityLabel
      rowsAffected
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AuditEventsQuery, AuditEventsQueryVariables>;
export const AutomationReviewsDocument = new TypedDocumentString(`
    query AutomationReviews($criteria: AutomationReviewSearchCriteria!) {
  automationReviews(criteria: $criteria) {
    results {
      token
      profileToken
      ruleToken
      kind
      state
      outcome
      createdBy
      createdAt
      approvedAt
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AutomationReviewsQuery, AutomationReviewsQueryVariables>;
export const AutomationReviewDetailDocument = new TypedDocumentString(`
    query AutomationReviewDetail($token: String!) {
  automationReview(token: $token) {
    consumedVersion
    token
    profileToken
    ruleToken
    kind
    state
    outcome
    reviewDigest
    draftDigest
    baselineDigest
    baselineVersion
    createdBy
    createdAt
    requiredApprovals
    approvedAt
    expiresAt
    decidedBy
    decidedAt
    note
    draftAuthors
    reasons
    deviceTokens
    profileChanges {
      area
      key
      change
      automation
    }
    approvals {
      principal
      approvedAt
      policyRevision
    }
    windows {
      role
      start
      end
    }
    shiftWindowSeconds
    expectationInputs {
      window
      name
      expect
    }
    fidelity {
      status
      reasons
      label
    }
    expectations {
      index
      name
      window
      verdict
      baseline
      reason
      baselineReason
      evidence {
        device
        at
        value
        spanSeconds
      }
    }
    windowResults {
      role
      start
      end
      leadInStart
      stream
      firstSeq
      lastSeq
      inputDigest
      degraded
      changesTruncated
      counts {
        unchanged
        added
        removed
        shifted
        contentChanged
      }
      devices {
        device
        readings {
          key
          count
        }
        versions {
          key
          count
        }
        stateBase
        stateDraft
        divergence
        lateBase
        lateDraft
        first
        last
      }
      changes {
        kind
        device
        subject
        discriminator
        baseAt
        draftAt
        shiftSeconds
        contentChanged
        afterDivergence
        baseContent {
          severity
          payload
          relativeExpirySeconds
          expiryLabel
          configDigest
          bodyDigest
          method
        }
        draftContent {
          severity
          payload
          relativeExpirySeconds
          expiryLabel
          configDigest
          bodyDigest
          method
        }
        reading {
          device
          at
          value
          spanSeconds
        }
      }
    }
    inputDigest
    resultDigest
    engineBuild
    result
    matchesCurrentDraft
  }
}
    `) as unknown as TypedDocumentString<AutomationReviewDetailQuery, AutomationReviewDetailQueryVariables>;
export const RunAutomationReviewDocument = new TypedDocumentString(`
    mutation RunAutomationReview($input: RunAutomationReviewInput!) {
  runAutomationReview(input: $input) {
    token
  }
}
    `) as unknown as TypedDocumentString<RunAutomationReviewMutation, RunAutomationReviewMutationVariables>;
export const ApproveAutomationReviewDocument = new TypedDocumentString(`
    mutation ApproveAutomationReview($token: String!, $digest: String!) {
  approveAutomationReview(token: $token, digest: $digest) {
    token
    state
  }
}
    `) as unknown as TypedDocumentString<ApproveAutomationReviewMutation, ApproveAutomationReviewMutationVariables>;
export const RejectAutomationReviewDocument = new TypedDocumentString(`
    mutation RejectAutomationReview($token: String!, $note: String) {
  rejectAutomationReview(token: $token, note: $note) {
    token
    state
  }
}
    `) as unknown as TypedDocumentString<RejectAutomationReviewMutation, RejectAutomationReviewMutationVariables>;
export const AutomationReviewPolicyDocument = new TypedDocumentString(`
    query AutomationReviewPolicy($profileToken: String!) {
  automationReviewPolicy(profileToken: $profileToken) {
    profileToken
    effective {
      required
      requiredApprovals
      allowSelfApproval
      approvalTtlSeconds
      stepUpMaxAgeSeconds
    }
    revision
    updatedBy
    updatedAt
    pendingChange {
      token
      proposed {
        required
        requiredApprovals
        allowSelfApproval
        approvalTtlSeconds
        stepUpMaxAgeSeconds
      }
      proposedBy
      proposedAt
      effectiveAt
      state
      decidedBy
      decidedAt
    }
  }
}
    `) as unknown as TypedDocumentString<AutomationReviewPolicyQuery, AutomationReviewPolicyQueryVariables>;
export const SetAutomationReviewPolicyDocument = new TypedDocumentString(`
    mutation SetAutomationReviewPolicy($profileToken: String!, $settings: AutomationReviewPolicyInput!) {
  setAutomationReviewPolicy(profileToken: $profileToken, settings: $settings) {
    applied
    policy {
      profileToken
      effective {
        required
        requiredApprovals
        allowSelfApproval
        approvalTtlSeconds
        stepUpMaxAgeSeconds
      }
      revision
      updatedBy
      updatedAt
      pendingChange {
        token
        proposed {
          required
          requiredApprovals
          allowSelfApproval
          approvalTtlSeconds
          stepUpMaxAgeSeconds
        }
        proposedBy
        proposedAt
        effectiveAt
        state
        decidedBy
        decidedAt
      }
    }
  }
}
    `) as unknown as TypedDocumentString<SetAutomationReviewPolicyMutation, SetAutomationReviewPolicyMutationVariables>;
export const ApproveAutomationReviewPolicyChangeDocument = new TypedDocumentString(`
    mutation ApproveAutomationReviewPolicyChange($token: String!) {
  approveAutomationReviewPolicyChange(token: $token) {
    profileToken
    effective {
      required
      requiredApprovals
      allowSelfApproval
      approvalTtlSeconds
      stepUpMaxAgeSeconds
    }
    revision
    updatedBy
    updatedAt
    pendingChange {
      token
      proposed {
        required
        requiredApprovals
        allowSelfApproval
        approvalTtlSeconds
        stepUpMaxAgeSeconds
      }
      proposedBy
      proposedAt
      effectiveAt
      state
      decidedBy
      decidedAt
    }
  }
}
    `) as unknown as TypedDocumentString<ApproveAutomationReviewPolicyChangeMutation, ApproveAutomationReviewPolicyChangeMutationVariables>;
export const CancelAutomationReviewPolicyChangeDocument = new TypedDocumentString(`
    mutation CancelAutomationReviewPolicyChange($token: String!) {
  cancelAutomationReviewPolicyChange(token: $token) {
    profileToken
    effective {
      required
      requiredApprovals
      allowSelfApproval
      approvalTtlSeconds
      stepUpMaxAgeSeconds
    }
    revision
    updatedBy
    updatedAt
    pendingChange {
      token
      proposed {
        required
        requiredApprovals
        allowSelfApproval
        approvalTtlSeconds
        stepUpMaxAgeSeconds
      }
      proposedBy
      proposedAt
      effectiveAt
      state
      decidedBy
      decidedAt
    }
  }
}
    `) as unknown as TypedDocumentString<CancelAutomationReviewPolicyChangeMutation, CancelAutomationReviewPolicyChangeMutationVariables>;
export const AutomationReviewBreakGlassDocument = new TypedDocumentString(`
    query AutomationReviewBreakGlass($profileToken: String!) {
  automationReviewBreakGlass(profileToken: $profileToken) {
    action
    target
    reason
    actor
    at
  }
}
    `) as unknown as TypedDocumentString<AutomationReviewBreakGlassQuery, AutomationReviewBreakGlassQueryVariables>;
export const PreviewSelectorDocument = new TypedDocumentString(`
    query PreviewSelector($memberType: String!, $selector: String!, $pagination: PaginationInput!) {
  previewSelector(
    memberType: $memberType
    selector: $selector
    pagination: $pagination
  ) {
    valid
    error
    members {
      results {
        id
        token
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
}
    `) as unknown as TypedDocumentString<PreviewSelectorQuery, PreviewSelectorQueryVariables>;
export const DynamicGroupsDocument = new TypedDocumentString(`
    query DynamicGroups($criteria: EntityGroupSearchCriteria!) {
  entityGroups(criteria: $criteria) {
    results {
      id
      token
      name
      memberType
      membershipMode
      selector
    }
    pagination {
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DynamicGroupsQuery, DynamicGroupsQueryVariables>;
export const GroupMembersDocument = new TypedDocumentString(`
    query GroupMembers($tokens: [String!]!, $pagination: PaginationInput!) {
  entityGroupsByToken(tokens: $tokens) {
    token
    members(pagination: $pagination) {
      results {
        id
        token
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
}
    `) as unknown as TypedDocumentString<GroupMembersQuery, GroupMembersQueryVariables>;
export const BulkChangesDocument = new TypedDocumentString(`
    query BulkChanges($criteria: BulkChangeSearchCriteria!) {
  bulkChanges(criteria: $criteria) {
    results {
      token
      name
      kind
      dispatch
      evidence
      createdAt
      targetCount
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<BulkChangesQuery, BulkChangesQueryVariables>;
export const BulkChangeDocument = new TypedDocumentString(`
    query BulkChange($token: String!) {
  bulkChange(token: $token) {
    ...BulkChangeDetailFields
    lastErrorAt
    progress {
      retrying
    }
  }
}
    fragment BulkChangeDetailFields on BulkChange {
  token
  name
  kind
  dispatch
  evidence
  createdAt
  initiator
  targetKind
  targetCount
  executor
  pauseReason
  holdCode
  holdSince
  lastProgressAt
  lastErrorCode
  reversalOf {
    token
  }
  safety {
    effectivePostsPerSecond
    effectiveFailureThreshold
    effectiveAmbiguityThreshold
  }
  contractVersion
  contractDigest
  progress {
    planned
    posted
    refused
    skipped
    cancelled
    confirmed
    serverApplied
    failed
    superseded
    ambiguous
    resolved
    awaitingEvidence
  }
}`) as unknown as TypedDocumentString<BulkChangeQuery, BulkChangeQueryVariables>;
export const BulkChangeWithoutRetryDiagnosticsDocument = new TypedDocumentString(`
    query BulkChangeWithoutRetryDiagnostics($token: String!) {
  bulkChange(token: $token) {
    ...BulkChangeDetailFields
  }
}
    fragment BulkChangeDetailFields on BulkChange {
  token
  name
  kind
  dispatch
  evidence
  createdAt
  initiator
  targetKind
  targetCount
  executor
  pauseReason
  holdCode
  holdSince
  lastProgressAt
  lastErrorCode
  reversalOf {
    token
  }
  safety {
    effectivePostsPerSecond
    effectiveFailureThreshold
    effectiveAmbiguityThreshold
  }
  contractVersion
  contractDigest
  progress {
    planned
    posted
    refused
    skipped
    cancelled
    confirmed
    serverApplied
    failed
    superseded
    ambiguous
    resolved
    awaitingEvidence
  }
}`) as unknown as TypedDocumentString<BulkChangeWithoutRetryDiagnosticsQuery, BulkChangeWithoutRetryDiagnosticsQueryVariables>;
export const BulkChangeContractDocument = new TypedDocumentString(`
    query BulkChangeContract($token: String!) {
  bulkChange(token: $token) {
    contractDigest
    contract
  }
}
    `) as unknown as TypedDocumentString<BulkChangeContractQuery, BulkChangeContractQueryVariables>;
export const BulkChangeLinesDocument = new TypedDocumentString(`
    query BulkChangeLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {
  bulkChangeLines(token: $token, criteria: $criteria) {
    results {
      ordinal
      targetToken
      redacted
      posting
      settlement
      code
      detail
      lastErrorCode
    }
    pagination {
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<BulkChangeLinesQuery, BulkChangeLinesQueryVariables>;
export const PlanBulkChangeDocument = new TypedDocumentString(`
    query PlanBulkChange($request: BulkChangeCreateRequest!) {
  planBulkChange(request: $request) {
    admittedCount
    refusedCount
    refusals {
      ordinal
      token
      code
    }
    planDigest
  }
}
    `) as unknown as TypedDocumentString<PlanBulkChangeQuery, PlanBulkChangeQueryVariables>;
export const CreateBulkChangeDocument = new TypedDocumentString(`
    mutation CreateBulkChange($request: BulkChangeCreateRequest!) {
  createBulkChange(request: $request) {
    token
    planDigest
  }
}
    `) as unknown as TypedDocumentString<CreateBulkChangeMutation, CreateBulkChangeMutationVariables>;
export const StartBulkChangeDocument = new TypedDocumentString(`
    mutation StartBulkChange($token: String!, $contractDigest: String!) {
  startBulkChange(token: $token, contractDigest: $contractDigest) {
    dispatch
  }
}
    `) as unknown as TypedDocumentString<StartBulkChangeMutation, StartBulkChangeMutationVariables>;
export const PauseBulkChangeDocument = new TypedDocumentString(`
    mutation PauseBulkChange($token: String!) {
  pauseBulkChange(token: $token) {
    dispatch
  }
}
    `) as unknown as TypedDocumentString<PauseBulkChangeMutation, PauseBulkChangeMutationVariables>;
export const AbortBulkChangeDocument = new TypedDocumentString(`
    mutation AbortBulkChange($token: String!) {
  abortBulkChange(token: $token) {
    dispatch
  }
}
    `) as unknown as TypedDocumentString<AbortBulkChangeMutation, AbortBulkChangeMutationVariables>;
export const PreviewBulkChangeResumeDocument = new TypedDocumentString(`
    query PreviewBulkChangeResume($token: String!, $safety: BulkChangeSafetyInput) {
  previewBulkChangeResume(token: $token, safety: $safety) {
    withinContract
    thresholdStillExceeded
    contractDigest
    contract
  }
}
    `) as unknown as TypedDocumentString<PreviewBulkChangeResumeQuery, PreviewBulkChangeResumeQueryVariables>;
export const ResumeBulkChangeDocument = new TypedDocumentString(`
    mutation ResumeBulkChange($token: String!, $safety: BulkChangeSafetyInput, $contractDigest: String!) {
  resumeBulkChange(
    token: $token
    safety: $safety
    contractDigest: $contractDigest
  ) {
    dispatch
  }
}
    `) as unknown as TypedDocumentString<ResumeBulkChangeMutation, ResumeBulkChangeMutationVariables>;
export const PreviewBulkChangeReversalDocument = new TypedDocumentString(`
    query PreviewBulkChangeReversal($request: BulkChangeReversalRequest!) {
  previewBulkChangeReversal(request: $request) {
    reversibleCount
    changedSinceCount
    redactedCount
    alreadyReversedCount
    notPostedCount
    planDigest
  }
}
    `) as unknown as TypedDocumentString<PreviewBulkChangeReversalQuery, PreviewBulkChangeReversalQueryVariables>;
export const ReverseBulkChangeDocument = new TypedDocumentString(`
    mutation ReverseBulkChange($request: BulkChangeReversalRequest!) {
  reverseBulkChange(request: $request) {
    token
    planDigest
  }
}
    `) as unknown as TypedDocumentString<ReverseBulkChangeMutation, ReverseBulkChangeMutationVariables>;
export const DeviceCredentialsDocument = new TypedDocumentString(`
    query DeviceCredentials($criteria: DeviceCredentialSearchCriteria!) {
  deviceCredentials(criteria: $criteria) {
    results {
      id
      token
      credentialType
      credentialId
      enabled
      expiresAt
      createdAt
      certificate {
        fingerprintSha256
        subjectCn
        serialHex
        notAfter
        trustAnchor {
          token
          name
          enabled
        }
      }
    }
    pagination {
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceCredentialsQuery, DeviceCredentialsQueryVariables>;
export const CreateDeviceCredentialDocument = new TypedDocumentString(`
    mutation CreateDeviceCredential($request: DeviceCredentialCreateRequest) {
  createDeviceCredential(request: $request) {
    id
    token
    credentialType
    credentialId
    enabled
    expiresAt
    certificate {
      fingerprintSha256
      subjectCn
      notAfter
    }
  }
}
    `) as unknown as TypedDocumentString<CreateDeviceCredentialMutation, CreateDeviceCredentialMutationVariables>;
export const UpdateDeviceCredentialDocument = new TypedDocumentString(`
    mutation UpdateDeviceCredential($token: String!, $request: DeviceCredentialUpdateRequest!) {
  updateDeviceCredential(token: $token, request: $request) {
    id
    token
    credentialType
    credentialId
    enabled
  }
}
    `) as unknown as TypedDocumentString<UpdateDeviceCredentialMutation, UpdateDeviceCredentialMutationVariables>;
export const DeleteDeviceCredentialDocument = new TypedDocumentString(`
    mutation DeleteDeviceCredential($token: String!) {
  deleteDeviceCredential(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteDeviceCredentialMutation, DeleteDeviceCredentialMutationVariables>;
export const CustomersDocument = new TypedDocumentString(`
    query Customers($criteria: CustomerSearchCriteria!) {
  customers(criteria: $criteria) {
    results {
      id
      token
      name
      description
      metadata
      createdAt
      updatedAt
      customerType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<CustomersQuery, CustomersQueryVariables>;
export const CustomerByTokenDocument = new TypedDocumentString(`
    query CustomerByToken($tokens: [String!]!) {
  customersByToken(tokens: $tokens) {
    id
    token
    name
    description
    metadata
    createdAt
    updatedAt
    customerType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<CustomerByTokenQuery, CustomerByTokenQueryVariables>;
export const CustomerNamesDocument = new TypedDocumentString(`
    query CustomerNames($tokens: [String!]!) {
  customersByToken(tokens: $tokens) {
    token
    name
  }
}
    `) as unknown as TypedDocumentString<CustomerNamesQuery, CustomerNamesQueryVariables>;
export const CreateCustomerDocument = new TypedDocumentString(`
    mutation CreateCustomer($request: CustomerCreateRequest) {
  createCustomer(request: $request) {
    id
    token
    name
    description
    metadata
    createdAt
    updatedAt
    customerType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<CreateCustomerMutation, CreateCustomerMutationVariables>;
export const UpdateCustomerDocument = new TypedDocumentString(`
    mutation UpdateCustomer($token: String!, $request: CustomerUpdateRequest!, $expectedUpdatedAt: String) {
  updateCustomer(
    token: $token
    request: $request
    expectedUpdatedAt: $expectedUpdatedAt
  ) {
    id
    token
    name
    description
    metadata
    createdAt
    updatedAt
    customerType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<UpdateCustomerMutation, UpdateCustomerMutationVariables>;
export const DeleteCustomerDocument = new TypedDocumentString(`
    mutation DeleteCustomer($token: String!) {
  deleteCustomer(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteCustomerMutation, DeleteCustomerMutationVariables>;
export const CustomerTypesDocument = new TypedDocumentString(`
    query CustomerTypes($criteria: CustomerTypeSearchCriteria!) {
  customerTypes(criteria: $criteria) {
    results {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      createdAt
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<CustomerTypesQuery, CustomerTypesQueryVariables>;
export const CustomerTypeByTokenDocument = new TypedDocumentString(`
    query CustomerTypeByToken($tokens: [String!]!) {
  customerTypesByToken(tokens: $tokens) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    createdAt
  }
}
    `) as unknown as TypedDocumentString<CustomerTypeByTokenQuery, CustomerTypeByTokenQueryVariables>;
export const CreateCustomerTypeDocument = new TypedDocumentString(`
    mutation CreateCustomerType($request: CustomerTypeCreateRequest) {
  createCustomerType(request: $request) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    createdAt
  }
}
    `) as unknown as TypedDocumentString<CreateCustomerTypeMutation, CreateCustomerTypeMutationVariables>;
export const UpdateCustomerTypeDocument = new TypedDocumentString(`
    mutation UpdateCustomerType($token: String!, $request: CustomerTypeUpdateRequest!) {
  updateCustomerType(token: $token, request: $request) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    createdAt
  }
}
    `) as unknown as TypedDocumentString<UpdateCustomerTypeMutation, UpdateCustomerTypeMutationVariables>;
export const DeleteCustomerTypeDocument = new TypedDocumentString(`
    mutation DeleteCustomerType($token: String!) {
  deleteCustomerType(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteCustomerTypeMutation, DeleteCustomerTypeMutationVariables>;
export const DeviceConfigurationDocument = new TypedDocumentString(`
    query DeviceConfiguration($deviceToken: String!) {
  deviceConfiguration(deviceToken: $deviceToken) {
    desired {
      revision
      digest
      document
      createdAt
      actor
    }
    reported {
      revision
      digest
      status
      errors
      reportedAt
      lastSyncAt
    }
    pending
    stale
    undeclared
    invalid
  }
}
    `) as unknown as TypedDocumentString<DeviceConfigurationQuery, DeviceConfigurationQueryVariables>;
export const DeviceConfigurationSummaryDocument = new TypedDocumentString(`
    query DeviceConfigurationSummary($deviceToken: String!) {
  deviceConfiguration(deviceToken: $deviceToken) {
    pending
    desired {
      revision
      createdAt
    }
    reported {
      status
      reportedAt
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceConfigurationSummaryQuery, DeviceConfigurationSummaryQueryVariables>;
export const DeviceConfigurationRevisionsDocument = new TypedDocumentString(`
    query DeviceConfigurationRevisions($deviceToken: String!, $pagination: PaginationInput!) {
  deviceConfigurationRevisions(deviceToken: $deviceToken, pagination: $pagination) {
    results {
      revision
      digest
      document
      createdAt
      actor
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceConfigurationRevisionsQuery, DeviceConfigurationRevisionsQueryVariables>;
export const DeviceConfigurationDeclarationDocument = new TypedDocumentString(`
    query DeviceConfigurationDeclaration($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) {
    token
    deviceType {
      token
      profile {
        token
        activeProfileVersion {
          version
          configurationDeclaration {
            key
            valueType
            description
          }
        }
      }
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceConfigurationDeclarationQuery, DeviceConfigurationDeclarationQueryVariables>;
export const RestoreDeviceConfigurationDocument = new TypedDocumentString(`
    mutation RestoreDeviceConfiguration($deviceToken: String!, $revision: Int!) {
  restoreDeviceConfiguration(deviceToken: $deviceToken, revision: $revision) {
    desired {
      revision
    }
  }
}
    `) as unknown as TypedDocumentString<RestoreDeviceConfigurationMutation, RestoreDeviceConfigurationMutationVariables>;
export const CopyDeviceConfigurationDocument = new TypedDocumentString(`
    mutation CopyDeviceConfiguration($fromDeviceToken: String!, $toDeviceToken: String!, $fromRevision: Int) {
  copyDeviceConfiguration(
    fromDeviceToken: $fromDeviceToken
    toDeviceToken: $toDeviceToken
    fromRevision: $fromRevision
  ) {
    desired {
      revision
    }
  }
}
    `) as unknown as TypedDocumentString<CopyDeviceConfigurationMutation, CopyDeviceConfigurationMutationVariables>;
export const ProfileConfigurationDeclarationDocument = new TypedDocumentString(`
    query ProfileConfigurationDeclaration($tokens: [String!]!) {
  deviceProfilesByToken(tokens: $tokens) {
    token
    configurationDeclaration {
      key
      valueType
      description
    }
  }
}
    `) as unknown as TypedDocumentString<ProfileConfigurationDeclarationQuery, ProfileConfigurationDeclarationQueryVariables>;
export const SetDeviceProfileConfigurationDeclarationDocument = new TypedDocumentString(`
    mutation SetDeviceProfileConfigurationDeclaration($token: String!, $keys: [ConfigurationKeyInput!]!) {
  setDeviceProfileConfigurationDeclaration(token: $token, keys: $keys) {
    token
    configurationDeclaration {
      key
      valueType
      description
    }
  }
}
    `) as unknown as TypedDocumentString<SetDeviceProfileConfigurationDeclarationMutation, SetDeviceProfileConfigurationDeclarationMutationVariables>;
export const DevicesDocument = new TypedDocumentString(`
    query Devices($criteria: DeviceSearchCriteria!) {
  devices(criteria: $criteria) {
    results {
      id
      token
      name
      description
      externalId
      metadata
      createdAt
      enabled
      disabledAt
      deviceType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DevicesQuery, DevicesQueryVariables>;
export const DeviceNamesDocument = new TypedDocumentString(`
    query DeviceNames($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) {
    token
    name
  }
}
    `) as unknown as TypedDocumentString<DeviceNamesQuery, DeviceNamesQueryVariables>;
export const DeviceByTokenDocument = new TypedDocumentString(`
    query DeviceByToken($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) {
    id
    token
    name
    description
    externalId
    aliases {
      scheme
      value
    }
    metadata
    createdAt
    enabled
    disabledAt
    gateway {
      token
      name
    }
    deviceType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceByTokenQuery, DeviceByTokenQueryVariables>;
export const DeviceInstalledPositionDocument = new TypedDocumentString(`
    query DeviceInstalledPosition($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) {
    installedPosition {
      latitude
      longitude
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceInstalledPositionQuery, DeviceInstalledPositionQueryVariables>;
export const DeviceEsimDocument = new TypedDocumentString(`
    query DeviceESIM($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) {
    esim {
      eid
      iccid
      activeProfile
      connectivityProvider
      source
      observedAt
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceEsimQuery, DeviceEsimQueryVariables>;
export const SeedDeviceEsimDocument = new TypedDocumentString(`
    mutation SeedDeviceEsim($request: DeviceESIMSeedRequest!) {
  seedDeviceEsim(request: $request)
}
    `) as unknown as TypedDocumentString<SeedDeviceEsimMutation, SeedDeviceEsimMutationVariables>;
export const DeviceTokenQuarantineDocument = new TypedDocumentString(`
    query DeviceTokenQuarantine($token: String!) {
  deviceTokenQuarantine(token: $token) {
    quarantined
  }
}
    `) as unknown as TypedDocumentString<DeviceTokenQuarantineQuery, DeviceTokenQuarantineQueryVariables>;
export const CreateDeviceDocument = new TypedDocumentString(`
    mutation CreateDevice($request: DeviceCreateRequest) {
  createDevice(request: $request) {
    id
    token
    name
    description
    externalId
    metadata
    createdAt
    enabled
    disabledAt
    deviceType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<CreateDeviceMutation, CreateDeviceMutationVariables>;
export const CreateDevicesDocument = new TypedDocumentString(`
    mutation CreateDevices($request: DeviceBulkCreateRequest!) {
  createDevices(request: $request) {
    id
    token
    name
  }
}
    `) as unknown as TypedDocumentString<CreateDevicesMutation, CreateDevicesMutationVariables>;
export const ImportDevicesDocument = new TypedDocumentString(`
    mutation ImportDevices($rows: [DeviceImportRow!]!, $mode: DeviceImportMode!, $dryRun: Boolean!) {
  importDevices(rows: $rows, mode: $mode, dryRun: $dryRun) {
    dryRun
    created
    exists
    conflict
    invalid
    refused
    rows {
      row
      token
      outcome
      code
      message
    }
  }
}
    `) as unknown as TypedDocumentString<ImportDevicesMutation, ImportDevicesMutationVariables>;
export const UpdateDeviceDocument = new TypedDocumentString(`
    mutation UpdateDevice($token: String!, $request: DeviceUpdateRequest!, $breakGlassReason: String) {
  updateDevice(
    token: $token
    request: $request
    breakGlassReason: $breakGlassReason
  ) {
    id
    token
    name
    description
    externalId
    metadata
    createdAt
    enabled
    disabledAt
    deviceType {
      id
      token
      name
      icon
      backgroundColor
      foregroundColor
      borderColor
    }
  }
}
    `) as unknown as TypedDocumentString<UpdateDeviceMutation, UpdateDeviceMutationVariables>;
export const DeviceGatewayDocument = new TypedDocumentString(`
    query DeviceGateway($tokens: [String!]!, $pagination: PaginationInput!) {
  devicesByToken(tokens: $tokens) {
    token
    gateway {
      token
      name
      enabled
    }
    children(pagination: $pagination) {
      results {
        token
        name
        enabled
      }
      pagination {
        totalRecords
      }
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceGatewayQuery, DeviceGatewayQueryVariables>;
export const AssignDeviceGatewayDocument = new TypedDocumentString(`
    mutation AssignDeviceGateway($deviceToken: String!, $gatewayToken: String!) {
  assignDeviceGateway(deviceToken: $deviceToken, gatewayToken: $gatewayToken) {
    token
  }
}
    `) as unknown as TypedDocumentString<AssignDeviceGatewayMutation, AssignDeviceGatewayMutationVariables>;
export const ClearDeviceGatewayDocument = new TypedDocumentString(`
    mutation ClearDeviceGateway($deviceToken: String!) {
  clearDeviceGateway(deviceToken: $deviceToken) {
    token
  }
}
    `) as unknown as TypedDocumentString<ClearDeviceGatewayMutation, ClearDeviceGatewayMutationVariables>;
export const DeleteDeviceDocument = new TypedDocumentString(`
    mutation DeleteDevice($token: String!) {
  deleteDevice(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteDeviceMutation, DeleteDeviceMutationVariables>;
export const DeviceTypesDocument = new TypedDocumentString(`
    query DeviceTypes($criteria: DeviceTypeSearchCriteria!) {
  deviceTypes(criteria: $criteria) {
    results {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      manufacturer
      model
      metadata
      profile {
        token
        name
        category
      }
      maintenanceWindow {
        token
        name
        timezone
      }
      createdAt
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceTypesQuery, DeviceTypesQueryVariables>;
export const DeviceTypeByTokenDocument = new TypedDocumentString(`
    query DeviceTypeByToken($tokens: [String!]!) {
  deviceTypesByToken(tokens: $tokens) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    manufacturer
    model
    metadata
    profile {
      token
      name
      category
    }
    maintenanceWindow {
      token
      name
      timezone
    }
    createdAt
  }
}
    `) as unknown as TypedDocumentString<DeviceTypeByTokenQuery, DeviceTypeByTokenQueryVariables>;
export const CreateDeviceTypeDocument = new TypedDocumentString(`
    mutation CreateDeviceType($request: DeviceTypeCreateRequest) {
  createDeviceType(request: $request) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    manufacturer
    model
    metadata
    profile {
      token
      name
      category
    }
    maintenanceWindow {
      token
      name
      timezone
    }
    createdAt
  }
}
    `) as unknown as TypedDocumentString<CreateDeviceTypeMutation, CreateDeviceTypeMutationVariables>;
export const UpdateDeviceTypeDocument = new TypedDocumentString(`
    mutation UpdateDeviceType($token: String!, $request: DeviceTypeUpdateRequest!, $breakGlassReason: String) {
  updateDeviceType(
    token: $token
    request: $request
    breakGlassReason: $breakGlassReason
  ) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    manufacturer
    model
    metadata
    profile {
      token
      name
      category
    }
    maintenanceWindow {
      token
      name
      timezone
    }
    createdAt
  }
}
    `) as unknown as TypedDocumentString<UpdateDeviceTypeMutation, UpdateDeviceTypeMutationVariables>;
export const DeleteDeviceTypeDocument = new TypedDocumentString(`
    mutation DeleteDeviceType($token: String!) {
  deleteDeviceType(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteDeviceTypeMutation, DeleteDeviceTypeMutationVariables>;
export const EntityGroupsDocument = new TypedDocumentString(`
    query EntityGroups($criteria: EntityGroupSearchCriteria!) {
  entityGroups(criteria: $criteria) {
    results {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      createdAt
      updatedAt
      memberType
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<EntityGroupsQuery, EntityGroupsQueryVariables>;
export const EntityGroupByTokenDocument = new TypedDocumentString(`
    query EntityGroupByToken($tokens: [String!]!) {
  entityGroupsByToken(tokens: $tokens) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    createdAt
    updatedAt
    memberType
  }
}
    `) as unknown as TypedDocumentString<EntityGroupByTokenQuery, EntityGroupByTokenQueryVariables>;
export const CreateEntityGroupDocument = new TypedDocumentString(`
    mutation CreateEntityGroup($request: EntityGroupCreateRequest) {
  createEntityGroup(request: $request) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    createdAt
    updatedAt
    memberType
  }
}
    `) as unknown as TypedDocumentString<CreateEntityGroupMutation, CreateEntityGroupMutationVariables>;
export const UpdateEntityGroupDocument = new TypedDocumentString(`
    mutation UpdateEntityGroup($token: String!, $request: EntityGroupUpdateRequest!, $expectedUpdatedAt: String) {
  updateEntityGroup(
    token: $token
    request: $request
    expectedUpdatedAt: $expectedUpdatedAt
  ) {
    id
    token
    name
    description
    icon
    backgroundColor
    foregroundColor
    borderColor
    imageUrl
    metadata
    createdAt
    updatedAt
    memberType
  }
}
    `) as unknown as TypedDocumentString<UpdateEntityGroupMutation, UpdateEntityGroupMutationVariables>;
export const DeleteEntityGroupDocument = new TypedDocumentString(`
    mutation DeleteEntityGroup($token: String!) {
  deleteEntityGroup(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteEntityGroupMutation, DeleteEntityGroupMutationVariables>;
export const GroupAccessDocument = new TypedDocumentString(`
    query GroupAccess($tokens: [String!]!) {
  entityGroupsByToken(tokens: $tokens) {
    token
    memberType
    membershipMode
    activeVersion
    accessScope
  }
}
    `) as unknown as TypedDocumentString<GroupAccessQuery, GroupAccessQueryVariables>;
export const SetEntityGroupAccessScopeDocument = new TypedDocumentString(`
    mutation SetEntityGroupAccessScope($token: String!, $enabled: Boolean!) {
  setEntityGroupAccessScope(token: $token, enabled: $enabled) {
    token
    memberType
    membershipMode
    activeVersion
    accessScope
  }
}
    `) as unknown as TypedDocumentString<SetEntityGroupAccessScopeMutation, SetEntityGroupAccessScopeMutationVariables>;
export const PublishEntityGroupDocument = new TypedDocumentString(`
    mutation PublishEntityGroup($token: String!, $expectedActiveVersion: Int) {
  publishEntityGroup(token: $token, expectedActiveVersion: $expectedActiveVersion) {
    version
  }
}
    `) as unknown as TypedDocumentString<PublishEntityGroupMutation, PublishEntityGroupMutationVariables>;
export const AccessScopeGroupsDocument = new TypedDocumentString(`
    query AccessScopeGroups($criteria: EntityGroupSearchCriteria!) {
  entityGroups(criteria: $criteria) {
    results {
      token
      name
    }
  }
}
    `) as unknown as TypedDocumentString<AccessScopeGroupsQuery, AccessScopeGroupsQueryVariables>;
export const GroupNamesDocument = new TypedDocumentString(`
    query GroupNames($tokens: [String!]!) {
  entityGroupsByToken(tokens: $tokens) {
    token
    name
  }
}
    `) as unknown as TypedDocumentString<GroupNamesQuery, GroupNamesQueryVariables>;
export const DeviceGroupTargetsDocument = new TypedDocumentString(`
    query DeviceGroupTargets($criteria: EntityGroupSearchCriteria!) {
  entityGroups(criteria: $criteria) {
    results {
      token
      name
      membershipMode
      activeVersion
    }
    pagination {
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceGroupTargetsQuery, DeviceGroupTargetsQueryVariables>;
export const DeviceProfilesDocument = new TypedDocumentString(`
    query DeviceProfiles($criteria: DeviceProfileSearchCriteria!) {
  deviceProfiles(criteria: $criteria) {
    results {
      id
      token
      name
      description
      category
      activeVersion
      deviceTypeCount
      metadata
      location {
        expectedAccuracyMeters
        expectedUpdateIntervalSeconds
      }
      createdAt
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceProfilesQuery, DeviceProfilesQueryVariables>;
export const DeviceProfileByTokenDocument = new TypedDocumentString(`
    query DeviceProfileByToken($tokens: [String!]!) {
  deviceProfilesByToken(tokens: $tokens) {
    id
    token
    name
    description
    category
    activeVersion
    deviceTypeCount
    metadata
    location {
      expectedAccuracyMeters
      expectedUpdateIntervalSeconds
    }
    createdAt
  }
}
    `) as unknown as TypedDocumentString<DeviceProfileByTokenQuery, DeviceProfileByTokenQueryVariables>;
export const DeviceProfilePublishedVocabularyDocument = new TypedDocumentString(`
    query DeviceProfilePublishedVocabulary($tokens: [String!]!) {
  deviceProfilesByToken(tokens: $tokens) {
    activeProfileVersion {
      version
      metrics {
        metricKey
        dataType
        unit
        calculated
      }
      commands {
        commandKey
        name
        description
        parameterSchema
        impact
      }
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceProfilePublishedVocabularyQuery, DeviceProfilePublishedVocabularyQueryVariables>;
export const CreateDeviceProfileDocument = new TypedDocumentString(`
    mutation CreateDeviceProfile($request: DeviceProfileCreateRequest) {
  createDeviceProfile(request: $request) {
    id
    token
    name
    description
    category
    activeVersion
    deviceTypeCount
    metadata
    location {
      expectedAccuracyMeters
      expectedUpdateIntervalSeconds
    }
    createdAt
  }
}
    `) as unknown as TypedDocumentString<CreateDeviceProfileMutation, CreateDeviceProfileMutationVariables>;
export const UpdateDeviceProfileDocument = new TypedDocumentString(`
    mutation UpdateDeviceProfile($token: String!, $request: DeviceProfileUpdateRequest!) {
  updateDeviceProfile(token: $token, request: $request) {
    id
    token
    name
    description
    category
    activeVersion
    deviceTypeCount
    metadata
    location {
      expectedAccuracyMeters
      expectedUpdateIntervalSeconds
    }
    createdAt
  }
}
    `) as unknown as TypedDocumentString<UpdateDeviceProfileMutation, UpdateDeviceProfileMutationVariables>;
export const RenameDeviceProfileDocument = new TypedDocumentString(`
    mutation RenameDeviceProfile($token: String!, $newToken: String!) {
  renameDeviceProfile(token: $token, newToken: $newToken) {
    id
    token
  }
}
    `) as unknown as TypedDocumentString<RenameDeviceProfileMutation, RenameDeviceProfileMutationVariables>;
export const DeleteDeviceProfileDocument = new TypedDocumentString(`
    mutation DeleteDeviceProfile($token: String!) {
  deleteDeviceProfile(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteDeviceProfileMutation, DeleteDeviceProfileMutationVariables>;
export const DeviceProfileVersionsDocument = new TypedDocumentString(`
    query DeviceProfileVersions($token: String!) {
  deviceProfileVersions(token: $token) {
    automationReviewToken
    version
    label
    description
    publishedAt
    publishedBy
  }
}
    `) as unknown as TypedDocumentString<DeviceProfileVersionsQuery, DeviceProfileVersionsQueryVariables>;
export const DeviceProfileThingModelDocument = new TypedDocumentString(`
    query DeviceProfileThingModel($token: String!, $offset: Int) {
  deviceProfileVersions(token: $token, limit: 1, offset: $offset) {
    version
    thingModel
  }
}
    `) as unknown as TypedDocumentString<DeviceProfileThingModelQuery, DeviceProfileThingModelQueryVariables>;
export const FacetValuesDocument = new TypedDocumentString(`
    query FacetValues($facet: DeviceFacet!) {
  facetValues(facet: $facet)
}
    `) as unknown as TypedDocumentString<FacetValuesQuery, FacetValuesQueryVariables>;
export const PublishDeviceProfileDocument = new TypedDocumentString(`
    mutation PublishDeviceProfile($token: String!, $label: String, $description: String, $automationReviewToken: String) {
  publishDeviceProfile(
    token: $token
    label: $label
    description: $description
    automationReviewToken: $automationReviewToken
  ) {
    version
  }
}
    `) as unknown as TypedDocumentString<PublishDeviceProfileMutation, PublishDeviceProfileMutationVariables>;
export const RollbackDeviceProfileDocument = new TypedDocumentString(`
    mutation RollbackDeviceProfile($token: String!, $version: Int!, $breakGlassReason: String) {
  rollbackDeviceProfile(
    token: $token
    version: $version
    breakGlassReason: $breakGlassReason
  ) {
    token
    activeVersion
  }
}
    `) as unknown as TypedDocumentString<RollbackDeviceProfileMutation, RollbackDeviceProfileMutationVariables>;
export const MetricDefinitionsDocument = new TypedDocumentString(`
    query MetricDefinitions($criteria: MetricDefinitionSearchCriteria!) {
  metricDefinitions(criteria: $criteria) {
    results {
      id
      token
      name
      description
      metricKey
      dataType
      unit
      minValue
      maxValue
      enum
      descriptor
      metadata
      expression
      calculated
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<MetricDefinitionsQuery, MetricDefinitionsQueryVariables>;
export const CreateMetricDefinitionDocument = new TypedDocumentString(`
    mutation CreateMetricDefinition($request: MetricDefinitionCreateRequest) {
  createMetricDefinition(request: $request) {
    id
    token
  }
}
    `) as unknown as TypedDocumentString<CreateMetricDefinitionMutation, CreateMetricDefinitionMutationVariables>;
export const UpdateMetricDefinitionDocument = new TypedDocumentString(`
    mutation UpdateMetricDefinition($token: String!, $request: MetricDefinitionUpdateRequest!) {
  updateMetricDefinition(token: $token, request: $request) {
    id
    token
  }
}
    `) as unknown as TypedDocumentString<UpdateMetricDefinitionMutation, UpdateMetricDefinitionMutationVariables>;
export const TestMetricFormulaDocument = new TypedDocumentString(`
    query TestMetricFormula($profileToken: String!, $expression: String!, $dataType: String!, $metricKey: String, $minValue: Float, $maxValue: Float, $sample: [MetricValueInput!]!, $constants: [MetricValueInput!]) {
  testMetricFormula(
    profileToken: $profileToken
    expression: $expression
    dataType: $dataType
    metricKey: $metricKey
    minValue: $minValue
    maxValue: $maxValue
    sample: $sample
    constants: $constants
  ) {
    compileError
    value
    skippedReason
    inputs
    chain
    measuredInputs
    constants
    warnings
    estimatedCost
  }
}
    `) as unknown as TypedDocumentString<TestMetricFormulaQuery, TestMetricFormulaQueryVariables>;
export const DeleteMetricDefinitionDocument = new TypedDocumentString(`
    mutation DeleteMetricDefinition($token: String!) {
  deleteMetricDefinition(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteMetricDefinitionMutation, DeleteMetricDefinitionMutationVariables>;
export const CommandDefinitionsDocument = new TypedDocumentString(`
    query CommandDefinitions($criteria: CommandDefinitionSearchCriteria!) {
  commandDefinitions(criteria: $criteria) {
    results {
      id
      token
      name
      description
      commandKey
      parameterSchema
      impact
      metadata
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<CommandDefinitionsQuery, CommandDefinitionsQueryVariables>;
export const DeviceCommandVocabularyDocument = new TypedDocumentString(`
    query DeviceCommandVocabulary($deviceToken: String!) {
  deviceCommandVocabulary(deviceToken: $deviceToken) {
    constrained
    commands {
      commandKey
      name
      description
      parameterSchema
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceCommandVocabularyQuery, DeviceCommandVocabularyQueryVariables>;
export const DeviceLocationDeclarationDocument = new TypedDocumentString(`
    query DeviceLocationDeclaration($deviceToken: String!) {
  deviceLocationDeclaration(deviceToken: $deviceToken) {
    declared
    declaration {
      expectedAccuracyMeters
      expectedUpdateIntervalSeconds
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceLocationDeclarationQuery, DeviceLocationDeclarationQueryVariables>;
export const DeviceMetricVocabularyDocument = new TypedDocumentString(`
    query DeviceMetricVocabulary($deviceToken: String!) {
  deviceMetricVocabulary(deviceToken: $deviceToken) {
    metrics {
      metricKey
      dataType
      unit
      minValue
      maxValue
      allowedValues
      calculated
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceMetricVocabularyQuery, DeviceMetricVocabularyQueryVariables>;
export const CreateCommandDefinitionDocument = new TypedDocumentString(`
    mutation CreateCommandDefinition($request: CommandDefinitionCreateRequest) {
  createCommandDefinition(request: $request) {
    id
    token
  }
}
    `) as unknown as TypedDocumentString<CreateCommandDefinitionMutation, CreateCommandDefinitionMutationVariables>;
export const UpdateCommandDefinitionDocument = new TypedDocumentString(`
    mutation UpdateCommandDefinition($token: String!, $request: CommandDefinitionUpdateRequest!) {
  updateCommandDefinition(token: $token, request: $request) {
    id
    token
  }
}
    `) as unknown as TypedDocumentString<UpdateCommandDefinitionMutation, UpdateCommandDefinitionMutationVariables>;
export const DeleteCommandDefinitionDocument = new TypedDocumentString(`
    mutation DeleteCommandDefinition($token: String!) {
  deleteCommandDefinition(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteCommandDefinitionMutation, DeleteCommandDefinitionMutationVariables>;
export const DetectionRulesDocument = new TypedDocumentString(`
    query DetectionRules($criteria: DetectionRuleSearchCriteria!) {
  detectionRules(criteria: $criteria) {
    results {
      id
      token
      name
      description
      definition
      authoringGraph
      enabled
      metadata
      entityGroupToken
      entityGroupVersion
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DetectionRulesQuery, DetectionRulesQueryVariables>;
export const ScopeGroupsDocument = new TypedDocumentString(`
    query ScopeGroups($criteria: EntityGroupSearchCriteria!) {
  entityGroups(criteria: $criteria) {
    results {
      token
      name
      memberType
      activeVersion
    }
    pagination {
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<ScopeGroupsQuery, ScopeGroupsQueryVariables>;
export const EntityGroupVersionsDocument = new TypedDocumentString(`
    query EntityGroupVersions($token: String!) {
  entityGroupVersions(token: $token) {
    version
    selector
    memberType
    label
  }
}
    `) as unknown as TypedDocumentString<EntityGroupVersionsQuery, EntityGroupVersionsQueryVariables>;
export const CreateDetectionRuleDocument = new TypedDocumentString(`
    mutation CreateDetectionRule($request: DetectionRuleCreateRequest!) {
  createDetectionRule(request: $request) {
    id
    token
  }
}
    `) as unknown as TypedDocumentString<CreateDetectionRuleMutation, CreateDetectionRuleMutationVariables>;
export const UpdateDetectionRuleDocument = new TypedDocumentString(`
    mutation UpdateDetectionRule($token: String!, $request: DetectionRuleUpdateRequest!) {
  updateDetectionRule(token: $token, request: $request) {
    id
    token
  }
}
    `) as unknown as TypedDocumentString<UpdateDetectionRuleMutation, UpdateDetectionRuleMutationVariables>;
export const DeleteDetectionRuleDocument = new TypedDocumentString(`
    mutation DeleteDetectionRule($token: String!) {
  deleteDetectionRule(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteDetectionRuleMutation, DeleteDetectionRuleMutationVariables>;
export const CalculatedMetricPlanDocument = new TypedDocumentString(`
    query CalculatedMetricPlan($profileToken: String!, $version: Int) {
  calculatedMetricPlan(profileToken: $profileToken, version: $version) {
    version
    activeSince
    calculated {
      key
      unit
      expression
      dataType
      minValue
      maxValue
      newInVersion
      changedSinceEarlier
      nameSharedWithOtherProfiles
      inputs
      measuredInputs
      constants
    }
    measured {
      key
      dataType
    }
  }
}
    `) as unknown as TypedDocumentString<CalculatedMetricPlanQuery, CalculatedMetricPlanQueryVariables>;
export const EntityAttributesDocument = new TypedDocumentString(`
    query EntityAttributes($criteria: EntityAttributeSearchCriteria!) {
  entityAttributes(criteria: $criteria) {
    results {
      id
      entityType
      scope
      attrKey
      valueType
      value
      lastUpdated
    }
    pagination {
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<EntityAttributesQuery, EntityAttributesQueryVariables>;
export const SetEntityAttributeDocument = new TypedDocumentString(`
    mutation SetEntityAttribute($request: EntityAttributeSetRequest!) {
  setEntityAttribute(request: $request) {
    id
    scope
    attrKey
    valueType
    value
  }
}
    `) as unknown as TypedDocumentString<SetEntityAttributeMutation, SetEntityAttributeMutationVariables>;
export const DeleteEntityAttributeDocument = new TypedDocumentString(`
    mutation DeleteEntityAttribute($entityType: String!, $entity: String!, $scope: String!, $attrKey: String!) {
  deleteEntityAttribute(
    entityType: $entityType
    entity: $entity
    scope: $scope
    attrKey: $attrKey
  )
}
    `) as unknown as TypedDocumentString<DeleteEntityAttributeMutation, DeleteEntityAttributeMutationVariables>;
export const ImportFacetValuesDocument = new TypedDocumentString(`
    mutation ImportFacetValues($rows: [FacetValueImportRow!]!, $dryRun: Boolean!) {
  importFacetValues(rows: $rows, dryRun: $dryRun) {
    row
    memberType
    token
    key
    outcome
    code
    message
  }
}
    `) as unknown as TypedDocumentString<ImportFacetValuesMutation, ImportFacetValuesMutationVariables>;
export const FacetKeysDocument = new TypedDocumentString(`
    query FacetKeys($criteria: FacetKeySearchCriteria!) {
  facetKeys(criteria: $criteria) {
    results {
      id
      memberType
      key
      valueType
      source
      values
      label
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<FacetKeysQuery, FacetKeysQueryVariables>;
export const SetFacetKeyDocument = new TypedDocumentString(`
    mutation SetFacetKey($request: FacetKeySetRequest!) {
  setFacetKey(request: $request) {
    memberType
    key
  }
}
    `) as unknown as TypedDocumentString<SetFacetKeyMutation, SetFacetKeyMutationVariables>;
export const DeleteFacetKeyDocument = new TypedDocumentString(`
    mutation DeleteFacetKey($memberType: String!, $key: String!) {
  deleteFacetKey(memberType: $memberType, key: $key)
}
    `) as unknown as TypedDocumentString<DeleteFacetKeyMutation, DeleteFacetKeyMutationVariables>;
export const GeoFencesDocument = new TypedDocumentString(`
    query GeoFences($criteria: GeoFenceSearchCriteria!) {
  geoFences(criteria: $criteria) {
    results {
      id
      token
      name
      description
      geometry
      kind
      metadata
      createdAt
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<GeoFencesQuery, GeoFencesQueryVariables>;
export const GeoFenceByTokenDocument = new TypedDocumentString(`
    query GeoFenceByToken($tokens: [String!]!) {
  geoFencesByToken(tokens: $tokens) {
    id
    token
    name
    description
    geometry
    kind
    metadata
    createdAt
  }
}
    `) as unknown as TypedDocumentString<GeoFenceByTokenQuery, GeoFenceByTokenQueryVariables>;
export const CreateGeoFenceDocument = new TypedDocumentString(`
    mutation CreateGeoFence($request: GeoFenceCreateRequest!) {
  createGeoFence(request: $request) {
    id
    token
    name
    description
    geometry
    kind
    metadata
    createdAt
  }
}
    `) as unknown as TypedDocumentString<CreateGeoFenceMutation, CreateGeoFenceMutationVariables>;
export const UpdateGeoFenceDocument = new TypedDocumentString(`
    mutation UpdateGeoFence($token: String!, $request: GeoFenceUpdateRequest!) {
  updateGeoFence(token: $token, request: $request) {
    id
    token
    name
    description
    geometry
    kind
    metadata
    createdAt
  }
}
    `) as unknown as TypedDocumentString<UpdateGeoFenceMutation, UpdateGeoFenceMutationVariables>;
export const DeleteGeoFenceDocument = new TypedDocumentString(`
    mutation DeleteGeoFence($token: String!) {
  deleteGeoFence(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteGeoFenceMutation, DeleteGeoFenceMutationVariables>;
export const CurrentFenceSetVersionDocument = new TypedDocumentString(`
    query CurrentFenceSetVersion {
  currentFenceSetVersion
}
    `) as unknown as TypedDocumentString<CurrentFenceSetVersionQuery, CurrentFenceSetVersionQueryVariables>;
export const GeoFenceSetSnapshotDocument = new TypedDocumentString(`
    query GeoFenceSetSnapshot($version: Int!, $pagination: PaginationInput!) {
  geoFenceSetSnapshot(version: $version) {
    version
    fences(pagination: $pagination) {
      results {
        token
        geometry
      }
      pagination {
        totalRecords
      }
    }
  }
}
    `) as unknown as TypedDocumentString<GeoFenceSetSnapshotQuery, GeoFenceSetSnapshotQueryVariables>;
export const IntegrationsDocument = new TypedDocumentString(`
    query Integrations($criteria: IntegrationSearchCriteria!) {
  integrations(criteria: $criteria) {
    results {
      id
      token
      name
      description
      type
      enabled
      identity
      generic
      linkMetrics
      tokenIssuedAt
      undecodedCount
      lastUndecodedAt
      lastUndecodedSample
      lastAuthFailureAt
      createdAt
      updatedAt
      deviceTypes {
        id
        token
        name
      }
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<IntegrationsQuery, IntegrationsQueryVariables>;
export const IntegrationByTokenDocument = new TypedDocumentString(`
    query IntegrationByToken($token: String!) {
  integration(token: $token) {
    id
    token
    name
    description
    type
    enabled
    identity
    generic
    linkMetrics
    tokenIssuedAt
    undecodedCount
    lastUndecodedAt
    lastUndecodedSample
    lastAuthFailureAt
    createdAt
    updatedAt
    deviceTypes {
      id
      token
      name
    }
  }
}
    `) as unknown as TypedDocumentString<IntegrationByTokenQuery, IntegrationByTokenQueryVariables>;
export const CreateIntegrationDocument = new TypedDocumentString(`
    mutation CreateIntegration($request: IntegrationCreateRequest!) {
  createIntegration(request: $request) {
    issuedToken
    integration {
      id
      token
      name
      description
      type
      enabled
      identity
      generic
      linkMetrics
      tokenIssuedAt
      undecodedCount
      lastUndecodedAt
      lastUndecodedSample
      lastAuthFailureAt
      createdAt
      updatedAt
      deviceTypes {
        id
        token
        name
      }
    }
  }
}
    `) as unknown as TypedDocumentString<CreateIntegrationMutation, CreateIntegrationMutationVariables>;
export const RotateIntegrationTokenDocument = new TypedDocumentString(`
    mutation RotateIntegrationToken($token: String!) {
  rotateIntegrationToken(token: $token) {
    issuedToken
    integration {
      id
      token
      name
      description
      type
      enabled
      identity
      generic
      linkMetrics
      tokenIssuedAt
      undecodedCount
      lastUndecodedAt
      lastUndecodedSample
      lastAuthFailureAt
      createdAt
      updatedAt
      deviceTypes {
        id
        token
        name
      }
    }
  }
}
    `) as unknown as TypedDocumentString<RotateIntegrationTokenMutation, RotateIntegrationTokenMutationVariables>;
export const UpdateIntegrationDocument = new TypedDocumentString(`
    mutation UpdateIntegration($token: String!, $request: IntegrationUpdateRequest!) {
  updateIntegration(token: $token, request: $request) {
    id
    token
    name
    description
    type
    enabled
    identity
    generic
    linkMetrics
    tokenIssuedAt
    undecodedCount
    lastUndecodedAt
    lastUndecodedSample
    lastAuthFailureAt
    createdAt
    updatedAt
    deviceTypes {
      id
      token
      name
    }
  }
}
    `) as unknown as TypedDocumentString<UpdateIntegrationMutation, UpdateIntegrationMutationVariables>;
export const DeleteIntegrationDocument = new TypedDocumentString(`
    mutation DeleteIntegration($token: String!) {
  deleteIntegration(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteIntegrationMutation, DeleteIntegrationMutationVariables>;
export const UnregisteredIntegrationDevicesDocument = new TypedDocumentString(`
    query UnregisteredIntegrationDevices($criteria: UnregisteredIntegrationDeviceSearchCriteria!) {
  unregisteredIntegrationDevices(criteria: $criteria) {
    results {
      id
      integration
      scheme
      value
      firstSeen
      lastSeen
      count
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<UnregisteredIntegrationDevicesQuery, UnregisteredIntegrationDevicesQueryVariables>;
export const ClearUnregisteredIntegrationDevicesDocument = new TypedDocumentString(`
    mutation ClearUnregisteredIntegrationDevices($integration: String!) {
  clearUnregisteredIntegrationDevices(integration: $integration)
}
    `) as unknown as TypedDocumentString<ClearUnregisteredIntegrationDevicesMutation, ClearUnregisteredIntegrationDevicesMutationVariables>;
export const MaintenanceWindowsDocument = new TypedDocumentString(`
    query MaintenanceWindows($criteria: MaintenanceWindowSearchCriteria!) {
  maintenanceWindows(criteria: $criteria) {
    results {
      id
      token
      name
      description
      timezone
      slots
      metadata
      createdAt
      updatedAt
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<MaintenanceWindowsQuery, MaintenanceWindowsQueryVariables>;
export const MaintenanceWindowByTokenDocument = new TypedDocumentString(`
    query MaintenanceWindowByToken($tokens: [String!]!) {
  maintenanceWindowsByToken(tokens: $tokens) {
    id
    token
    name
    description
    timezone
    slots
    metadata
    createdAt
    updatedAt
  }
}
    `) as unknown as TypedDocumentString<MaintenanceWindowByTokenQuery, MaintenanceWindowByTokenQueryVariables>;
export const CreateMaintenanceWindowDocument = new TypedDocumentString(`
    mutation CreateMaintenanceWindow($request: MaintenanceWindowCreateRequest!) {
  createMaintenanceWindow(request: $request) {
    id
    token
    name
    description
    timezone
    slots
    metadata
    createdAt
    updatedAt
  }
}
    `) as unknown as TypedDocumentString<CreateMaintenanceWindowMutation, CreateMaintenanceWindowMutationVariables>;
export const UpdateMaintenanceWindowDocument = new TypedDocumentString(`
    mutation UpdateMaintenanceWindow($token: String!, $request: MaintenanceWindowUpdateRequest!) {
  updateMaintenanceWindow(token: $token, request: $request) {
    id
    token
    name
    description
    timezone
    slots
    metadata
    createdAt
    updatedAt
  }
}
    `) as unknown as TypedDocumentString<UpdateMaintenanceWindowMutation, UpdateMaintenanceWindowMutationVariables>;
export const DeleteMaintenanceWindowDocument = new TypedDocumentString(`
    mutation DeleteMaintenanceWindow($token: String!) {
  deleteMaintenanceWindow(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteMaintenanceWindowMutation, DeleteMaintenanceWindowMutationVariables>;
export const MaintenanceWindowOpeningDocument = new TypedDocumentString(`
    query MaintenanceWindowOpening($token: String!, $at: String) {
  maintenanceWindowOpening(token: $token, at: $at) {
    found
    openNow
    dispatchAfter
    closes
  }
}
    `) as unknown as TypedDocumentString<MaintenanceWindowOpeningQuery, MaintenanceWindowOpeningQueryVariables>;
export const ProfileDecoderDocument = new TypedDocumentString(`
    query ProfileDecoder($tokens: [String!]!) {
  deviceProfilesByToken(tokens: $tokens) {
    token
    decoder {
      kind
      envVersion
      input
      document
      maxReadings
      estimatedCost
    }
    activeProfileVersion {
      version
      decoder {
        kind
        envVersion
        input
        document
        maxReadings
        estimatedCost
      }
    }
  }
}
    `) as unknown as TypedDocumentString<ProfileDecoderQuery, ProfileDecoderQueryVariables>;
export const SetDeviceProfileDecoderDocument = new TypedDocumentString(`
    mutation SetDeviceProfileDecoder($profileToken: String!, $document: String!) {
  setDeviceProfileDecoder(profileToken: $profileToken, document: $document) {
    token
    decoder {
      kind
      envVersion
      input
      document
      maxReadings
      estimatedCost
    }
  }
}
    `) as unknown as TypedDocumentString<SetDeviceProfileDecoderMutation, SetDeviceProfileDecoderMutationVariables>;
export const ClearDeviceProfileDecoderDocument = new TypedDocumentString(`
    mutation ClearDeviceProfileDecoder($profileToken: String!) {
  clearDeviceProfileDecoder(profileToken: $profileToken) {
    token
  }
}
    `) as unknown as TypedDocumentString<ClearDeviceProfileDecoderMutation, ClearDeviceProfileDecoderMutationVariables>;
export const TestPayloadDecoderDocument = new TypedDocumentString(`
    query TestPayloadDecoder($input: PayloadDecoderTestInput!) {
  testPayloadDecoder(input: $input) {
    ok
    ignored
    section
    readings {
      key
      value
    }
    skipped {
      key
      reason
    }
    error {
      reason
      path
      message
      offset
    }
    cost
    vectors {
      name
      ok
      error
      cost
    }
    uplinks
  }
}
    `) as unknown as TypedDocumentString<TestPayloadDecoderQuery, TestPayloadDecoderQueryVariables>;
export const PayloadDecoderFunctionsDocument = new TypedDocumentString(`
    query PayloadDecoderFunctions {
  payloadDecoderFunctions {
    name
    signature
    description
  }
}
    `) as unknown as TypedDocumentString<PayloadDecoderFunctionsQuery, PayloadDecoderFunctionsQueryVariables>;
export const PayloadDecoderHealthDocument = new TypedDocumentString(`
    query PayloadDecoderHealth($profileToken: String!, $minutes: Int) {
  payloadDecoderHealth(profileToken: $profileToken, minutes: $minutes) {
    decoded
    ignored
    failed
    suppressed
  }
}
    `) as unknown as TypedDocumentString<PayloadDecoderHealthQuery, PayloadDecoderHealthQueryVariables>;
export const PayloadDecoderSamplesDocument = new TypedDocumentString(`
    query PayloadDecoderSamples($profileToken: String!) {
  payloadDecoderSamples(profileToken: $profileToken) {
    id
    profileVersion
    createdAt
    deviceToken
    reason
    error
  }
}
    `) as unknown as TypedDocumentString<PayloadDecoderSamplesQuery, PayloadDecoderSamplesQueryVariables>;
export const ProvisioningProfilesDocument = new TypedDocumentString(`
    query ProvisioningProfiles($criteria: ProvisioningProfileSearchCriteria!) {
  provisioningProfiles(criteria: $criteria) {
    results {
      id
      token
      name
      description
      provisionKey
      strategy
      credentialType
      enabled
      expiresAt
      maxDevices
      provisionedDeviceCount
      secretIssued
      createdAt
      updatedAt
      deviceType {
        id
        token
        name
      }
      trustAnchor {
        token
        name
      }
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<ProvisioningProfilesQuery, ProvisioningProfilesQueryVariables>;
export const ProvisioningProfileByTokenDocument = new TypedDocumentString(`
    query ProvisioningProfileByToken($tokens: [String!]!) {
  provisioningProfilesByToken(tokens: $tokens) {
    id
    token
    name
    description
    provisionKey
    strategy
    credentialType
    enabled
    expiresAt
    maxDevices
    provisionedDeviceCount
    secretIssued
    x509RenewalEnabled
    x509RenewalGraceSeconds
    x509RetireOnFirstUse
    createdAt
    updatedAt
    deviceType {
      id
      token
      name
    }
    trustAnchor {
      token
      name
    }
  }
}
    `) as unknown as TypedDocumentString<ProvisioningProfileByTokenQuery, ProvisioningProfileByTokenQueryVariables>;
export const SetProvisioningProfileRenewalDocument = new TypedDocumentString(`
    mutation SetProvisioningProfileRenewal($token: String!, $input: X509RenewalPolicyInput!) {
  setProvisioningProfileRenewal(token: $token, input: $input) {
    x509RenewalEnabled
    x509RenewalGraceSeconds
    x509RetireOnFirstUse
  }
}
    `) as unknown as TypedDocumentString<SetProvisioningProfileRenewalMutation, SetProvisioningProfileRenewalMutationVariables>;
export const CreateProvisioningProfileDocument = new TypedDocumentString(`
    mutation CreateProvisioningProfile($request: ProvisioningProfileCreateRequest) {
  createProvisioningProfile(request: $request) {
    issuedSecret
    profile {
      id
      token
      name
      description
      provisionKey
      strategy
      credentialType
      enabled
      expiresAt
      maxDevices
      provisionedDeviceCount
      secretIssued
      createdAt
      updatedAt
      deviceType {
        id
        token
        name
      }
      trustAnchor {
        token
        name
      }
    }
  }
}
    `) as unknown as TypedDocumentString<CreateProvisioningProfileMutation, CreateProvisioningProfileMutationVariables>;
export const RotateProvisioningProfileSecretDocument = new TypedDocumentString(`
    mutation RotateProvisioningProfileSecret($token: String!) {
  rotateProvisioningProfileSecret(token: $token) {
    issuedSecret
    profile {
      id
      token
      name
      description
      provisionKey
      strategy
      credentialType
      enabled
      expiresAt
      maxDevices
      provisionedDeviceCount
      secretIssued
      createdAt
      updatedAt
      deviceType {
        id
        token
        name
      }
      trustAnchor {
        token
        name
      }
    }
  }
}
    `) as unknown as TypedDocumentString<RotateProvisioningProfileSecretMutation, RotateProvisioningProfileSecretMutationVariables>;
export const UpdateProvisioningProfileDocument = new TypedDocumentString(`
    mutation UpdateProvisioningProfile($token: String!, $request: ProvisioningProfileUpdateRequest!) {
  updateProvisioningProfile(token: $token, request: $request) {
    id
    token
    name
    description
    provisionKey
    strategy
    credentialType
    enabled
    expiresAt
    maxDevices
    provisionedDeviceCount
    secretIssued
    createdAt
    updatedAt
    deviceType {
      id
      token
      name
    }
    trustAnchor {
      token
      name
    }
  }
}
    `) as unknown as TypedDocumentString<UpdateProvisioningProfileMutation, UpdateProvisioningProfileMutationVariables>;
export const DeleteProvisioningProfileDocument = new TypedDocumentString(`
    mutation DeleteProvisioningProfile($token: String!) {
  deleteProvisioningProfile(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteProvisioningProfileMutation, DeleteProvisioningProfileMutationVariables>;
export const RevokeProvisionedDevicesDocument = new TypedDocumentString(`
    mutation RevokeProvisionedDevices($profileToken: String!) {
  revokeProvisionedDevices(profileToken: $profileToken)
}
    `) as unknown as TypedDocumentString<RevokeProvisionedDevicesMutation, RevokeProvisionedDevicesMutationVariables>;
export const ResetDeviceProvisioningDocument = new TypedDocumentString(`
    mutation ResetDeviceProvisioning($deviceToken: String!) {
  resetDeviceProvisioning(deviceToken: $deviceToken)
}
    `) as unknown as TypedDocumentString<ResetDeviceProvisioningMutation, ResetDeviceProvisioningMutationVariables>;
export const EarmarkedDeviceCountDocument = new TypedDocumentString(`
    query EarmarkedDeviceCount($profile: String!) {
  devices(
    criteria: { pageNumber: 1, pageSize: 1, expectedProvisioningProfile: $profile }
  ) {
    pagination {
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<EarmarkedDeviceCountQuery, EarmarkedDeviceCountQueryVariables>;
export const DeviceProvisioningDocument = new TypedDocumentString(`
    query DeviceProvisioning($tokens: [String!]!, $device: String!) {
  devicesByToken(tokens: $tokens) {
    token
    expectedProvisioningProfile {
      token
      name
    }
  }
  deviceCredentials(criteria: { pageNumber: 1, pageSize: 100, device: $device }) {
    results {
      token
      enabled
      provisioningProfile {
        token
        name
      }
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceProvisioningQuery, DeviceProvisioningQueryVariables>;
export const DeviceEarmarksDocument = new TypedDocumentString(`
    query DeviceEarmarks($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) {
    token
    expectedProvisioningProfile {
      token
      name
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceEarmarksQuery, DeviceEarmarksQueryVariables>;
export const EntityRelationshipsDocument = new TypedDocumentString(`
    query EntityRelationships($criteria: EntityRelationshipSearchCriteria!) {
  entityRelationships(criteria: $criteria) {
    results {
      id
      token
      sourceType
      source {
        id
        token
      }
      targetType
      target {
        id
        token
      }
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<EntityRelationshipsQuery, EntityRelationshipsQueryVariables>;
export const CreateEntityRelationshipsDocument = new TypedDocumentString(`
    mutation CreateEntityRelationships($requests: [EntityRelationshipCreateRequest!]!) {
  createEntityRelationships(requests: $requests) {
    id
    token
  }
}
    `) as unknown as TypedDocumentString<CreateEntityRelationshipsMutation, CreateEntityRelationshipsMutationVariables>;
export const RemoveEntityRelationshipsDocument = new TypedDocumentString(`
    mutation RemoveEntityRelationships($tokens: [String!]!) {
  removeEntityRelationships(tokens: $tokens)
}
    `) as unknown as TypedDocumentString<RemoveEntityRelationshipsMutation, RemoveEntityRelationshipsMutationVariables>;
export const DeviceReplacementsDocument = new TypedDocumentString(`
    query DeviceReplacements($criteria: DeviceReplacementSearchCriteria!) {
  deviceReplacements(criteria: $criteria) {
    results {
      id
      occurredTime
      actor
      reason
      unitIdentifier
      retiredCredentialTokens
      newCredentialToken
      newCredentialType
      device {
        id
        token
      }
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceReplacementsQuery, DeviceReplacementsQueryVariables>;
export const ReplaceDeviceDocument = new TypedDocumentString(`
    mutation ReplaceDevice($request: DeviceReplaceRequest!) {
  replaceDevice(request: $request) {
    device {
      id
      token
    }
    replacement {
      id
      occurredTime
      actor
      reason
      unitIdentifier
    }
    newCredential {
      id
      token
      credentialType
      credentialId
    }
    retiredCredentialTokens
    sessionsEnded
  }
}
    `) as unknown as TypedDocumentString<ReplaceDeviceMutation, ReplaceDeviceMutationVariables>;
export const ReplaceDevicePreviousDocument = new TypedDocumentString(`
    mutation ReplaceDevicePrevious($request: DeviceReplaceRequest!) {
  replaceDevice(request: $request) {
    device {
      id
      token
    }
    replacement {
      id
      occurredTime
      actor
      reason
      unitIdentifier
    }
    newCredential {
      id
      token
      credentialType
      credentialId
    }
    retiredCredentialTokens
  }
}
    `) as unknown as TypedDocumentString<ReplaceDevicePreviousMutation, ReplaceDevicePreviousMutationVariables>;
export const DeviceTrustAnchorsDocument = new TypedDocumentString(`
    query DeviceTrustAnchors($criteria: DeviceTrustAnchorSearchCriteria!) {
  deviceTrustAnchors(criteria: $criteria) {
    results {
      id
      token
      name
      description
      certificatePem
      fingerprintSha256
      subject
      issuer
      notBefore
      notAfter
      enabled
      credentialCount
      profileCount
      createdAt
      updatedAt
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<DeviceTrustAnchorsQuery, DeviceTrustAnchorsQueryVariables>;
export const DeviceTrustAnchorByTokenDocument = new TypedDocumentString(`
    query DeviceTrustAnchorByToken($tokens: [String!]!) {
  deviceTrustAnchorsByToken(tokens: $tokens) {
    id
    token
    name
    description
    certificatePem
    fingerprintSha256
    subject
    issuer
    notBefore
    notAfter
    enabled
    credentialCount
    profileCount
    createdAt
    updatedAt
  }
}
    `) as unknown as TypedDocumentString<DeviceTrustAnchorByTokenQuery, DeviceTrustAnchorByTokenQueryVariables>;
export const CreateDeviceTrustAnchorDocument = new TypedDocumentString(`
    mutation CreateDeviceTrustAnchor($request: DeviceTrustAnchorCreateRequest!) {
  createDeviceTrustAnchor(request: $request) {
    id
    token
    name
    fingerprintSha256
    subject
    notAfter
    enabled
  }
}
    `) as unknown as TypedDocumentString<CreateDeviceTrustAnchorMutation, CreateDeviceTrustAnchorMutationVariables>;
export const SetDeviceTrustAnchorEnabledDocument = new TypedDocumentString(`
    mutation SetDeviceTrustAnchorEnabled($token: String!, $request: DeviceTrustAnchorUpdateRequest!) {
  updateDeviceTrustAnchor(token: $token, request: $request) {
    id
    token
    enabled
  }
}
    `) as unknown as TypedDocumentString<SetDeviceTrustAnchorEnabledMutation, SetDeviceTrustAnchorEnabledMutationVariables>;
export const DeleteDeviceTrustAnchorDocument = new TypedDocumentString(`
    mutation DeleteDeviceTrustAnchor($token: String!) {
  deleteDeviceTrustAnchor(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteDeviceTrustAnchorMutation, DeleteDeviceTrustAnchorMutationVariables>;