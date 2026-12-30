/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** (Preview: may change in a minor release.) Local choices for a package. */
export type AutomationPackageBindings = {
  /** (Preview: may change in a minor release.) Bindings for package readings. */
  metrics: Array<AutomationPackageMetricBinding>;
  /** (Preview: may change in a minor release.) Target profile, omitted until chosen. */
  profileToken?: string | null | undefined;
  /** (Preview: may change in a minor release.) Tokens for proposed rules. */
  rules: Array<AutomationPackageRuleBinding>;
};

/** (Preview: may change in a minor release.) Reason a rule cannot be represented faithfully. */
export type AutomationPackageExportReason =
  /** (Preview: may change in a minor release.) Alarm key is dynamic. */
  | 'ALARM_KEY_NOT_FIXED'
  /** (Preview: may change in a minor release.) Rule is disabled. */
  | 'DISABLED'
  /** (Preview: may change in a minor release.) Rule targets a group. */
  | 'GROUP_SCOPED'
  /** (Preview: may change in a minor release.) Invalid definition. */
  | 'INVALID_RULE'
  /** (Preview: may change in a minor release.) Several readings match. */
  | 'METRIC_AMBIGUOUS'
  /** (Preview: may change in a minor release.) Input is absent or calculated. */
  | 'METRIC_NOT_MEASURED'
  /** (Preview: may change in a minor release.) Actions cannot be represented. */
  | 'UNSUPPORTED_ACTION'
  /** (Preview: may change in a minor release.) Condition cannot be represented. */
  | 'UNSUPPORTED_CONDITION'
  /** (Preview: may change in a minor release.) Conversion would change behavior. */
  | 'WOULD_CHANGE';

/** (Preview: may change in a minor release.) One reading mapped to a local measurement. */
export type AutomationPackageMetricBinding = {
  /** (Preview: may change in a minor release.) Measured key on the target. */
  metricKey: string;
  /** (Preview: may change in a minor release.) Reading key in the file. */
  packageKey: string;
};

/** (Preview: may change in a minor release.) Choice needed to finish planning. */
export type AutomationPackageMissing =
  /** (Preview: may change in a minor release.) Choose a measured key. */
  | 'MEASUREMENT'
  /** (Preview: may change in a minor release.) Choose a target profile. */
  | 'PROFILE'
  /** (Preview: may change in a minor release.) Choose a new rule token. */
  | 'RULE_TOKEN';

/** (Preview: may change in a minor release.) Reason the whole operation could not proceed. */
export type AutomationPackageRefusal =
  /** (Preview: may change in a minor release.) Evaluation capacity is busy. */
  | 'BUSY'
  /** (Preview: may change in a minor release.) Check could not run. */
  | 'CHECK_UNAVAILABLE'
  /** (Preview: may change in a minor release.) Invalid file or choices. */
  | 'INVALID_FILE'
  /** (Preview: may change in a minor release.) Selection cannot be exported. */
  | 'NOT_EXPORTABLE'
  /** (Preview: may change in a minor release.) Profile, version or selection unavailable. */
  | 'PROFILE_UNAVAILABLE'
  /** (Preview: may change in a minor release.) File or snapshot exceeds the size limit. */
  | 'TOO_LARGE'
  /** (Preview: may change in a minor release.) Too many readings or rules. */
  | 'TOO_MANY'
  /** (Preview: may change in a minor release.) Unsupported file version. */
  | 'UNKNOWN_FORMAT'
  /** (Preview: may change in a minor release.) Event processing is still upgrading. */
  | 'UPGRADE_IN_PROGRESS';

/** (Preview: may change in a minor release.) One new rule token. */
export type AutomationPackageRuleBinding = {
  /** (Preview: may change in a minor release.) Alarm key in the file. */
  alarmKey: string;
  /** (Preview: may change in a minor release.) Unused local token. */
  ruleToken: string;
};

/** (Preview: may change in a minor release.) Reason an alarm cannot be staged. */
export type AutomationPackageRuleRefusal =
  /** (Preview: may change in a minor release.) Profile forbids raising alarms. */
  | 'ALARMS_NOT_ALLOWED'
  /** (Preview: may change in a minor release.) Alarm key already used. */
  | 'ALARM_KEY_IN_USE'
  /** (Preview: may change in a minor release.) Existing rule generates dynamic keys. */
  | 'ALARM_KEY_UNPREDICTABLE'
  /** (Preview: may change in a minor release.) Engine check failed. */
  | 'CHECK_FAILED'
  /** (Preview: may change in a minor release.) Engine check could not run. */
  | 'CHECK_UNAVAILABLE'
  /** (Preview: may change in a minor release.) Publish or resolve pending changes first. */
  | 'DRAFT_NOT_CLEAN'
  /** (Preview: may change in a minor release.) Existing rule could not be read. */
  | 'EXISTING_RULE_UNREADABLE'
  /** (Preview: may change in a minor release.) Invalid rule token. */
  | 'INVALID_TOKEN'
  /** (Preview: may change in a minor release.) Several measurements match. */
  | 'METRIC_AMBIGUOUS'
  /** (Preview: may change in a minor release.) Calculated input. */
  | 'METRIC_CALCULATED'
  /** (Preview: may change in a minor release.) Measurement absent. */
  | 'METRIC_MISSING'
  /** (Preview: may change in a minor release.) Different value type. */
  | 'METRIC_TYPE_DIFFERS'
  /** (Preview: may change in a minor release.) Different unit. */
  | 'METRIC_UNIT_DIFFERS'
  /** (Preview: may change in a minor release.) Review protection is required. */
  | 'NOT_PROTECTED'
  /** (Preview: may change in a minor release.) No active version. */
  | 'NOT_PUBLISHED'
  /** (Preview: may change in a minor release.) Profile rule limit reached. */
  | 'RULE_LIMIT'
  /** (Preview: may change in a minor release.) Token chosen more than once. */
  | 'TOKEN_REPEATED'
  /** (Preview: may change in a minor release.) Token already used. */
  | 'TOKEN_TAKEN';

export type ExportAutomationPackageQueryVariables = Exact<{
  profileToken: string;
  version: number;
  ruleTokens: Array<string> | string;
  label: string;
  revision: number;
}>;


export type ExportAutomationPackageQuery = { exportAutomationPackage: { fileJson: string | null, refusal: AutomationPackageRefusal | null, rules: Array<{ ruleToken: string, name: string | null, exportable: boolean, reason: AutomationPackageExportReason | null }> } };

export type PlanAutomationPackageQueryVariables = Exact<{
  packageJson: string;
  bindings: AutomationPackageBindings;
}>;


export type PlanAutomationPackageQuery = { planAutomationPackage: { label: string | null, revision: number | null, refusal: AutomationPackageRefusal | null, metrics: Array<{ key: string, dataType: string, unit: string }>, alarms: Array<{ alarmKey: string, metric: string, op: string, threshold: number, forSeconds: number, severity: string, boundMetric: string | null, missing: Array<AutomationPackageMissing>, refusals: Array<AutomationPackageRuleRefusal>, existingRuleTokens: Array<string>, alreadyPresent: boolean, proposedDefinition: string | null, reviewedDigest: string | null, checks: Array<{ expect: string, value: number, seconds: number, passed: boolean }> }> } };

export type ApplyAutomationPackageRuleMutationVariables = Exact<{
  requestId: string;
  packageJson: string;
  bindings: AutomationPackageBindings;
  alarmKey: string;
  reviewedDigest: string;
}>;


export type ApplyAutomationPackageRuleMutation = { applyAutomationPackageRule: { profileToken: string, ruleToken: string, replayed: boolean, drifted: boolean } };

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

export const ExportAutomationPackageDocument = new TypedDocumentString(`
    query ExportAutomationPackage($profileToken: String!, $version: Int!, $ruleTokens: [String!]!, $label: String!, $revision: Int!) {
  exportAutomationPackage(
    profileToken: $profileToken
    version: $version
    ruleTokens: $ruleTokens
    label: $label
    revision: $revision
  ) {
    rules {
      ruleToken
      name
      exportable
      reason
    }
    fileJson
    refusal
  }
}
    `) as unknown as TypedDocumentString<ExportAutomationPackageQuery, ExportAutomationPackageQueryVariables>;
export const PlanAutomationPackageDocument = new TypedDocumentString(`
    query PlanAutomationPackage($packageJson: String!, $bindings: AutomationPackageBindings!) {
  planAutomationPackage(packageJson: $packageJson, bindings: $bindings) {
    label
    revision
    refusal
    metrics {
      key
      dataType
      unit
    }
    alarms {
      alarmKey
      metric
      op
      threshold
      forSeconds
      severity
      boundMetric
      missing
      refusals
      existingRuleTokens
      alreadyPresent
      checks {
        expect
        value
        seconds
        passed
      }
      proposedDefinition
      reviewedDigest
    }
  }
}
    `) as unknown as TypedDocumentString<PlanAutomationPackageQuery, PlanAutomationPackageQueryVariables>;
export const ApplyAutomationPackageRuleDocument = new TypedDocumentString(`
    mutation ApplyAutomationPackageRule($requestId: String!, $packageJson: String!, $bindings: AutomationPackageBindings!, $alarmKey: String!, $reviewedDigest: String!) {
  applyAutomationPackageRule(
    requestId: $requestId
    packageJson: $packageJson
    bindings: $bindings
    alarmKey: $alarmKey
    reviewedDigest: $reviewedDigest
  ) {
    profileToken
    ruleToken
    replayed
    drifted
  }
}
    `) as unknown as TypedDocumentString<ApplyAutomationPackageRuleMutation, ApplyAutomationPackageRuleMutationVariables>;