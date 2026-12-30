// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Alarm rules as a file: read them out of a published profile, compare a file with a local profile,
// and add ONE compared rule to that profile's draft. Its own module and generated documents, so the
// first download does not carry them.
import { gql, type RequestOptions } from '@devicechain/client';
import { graphql } from '@/gql/automation-packages';
import type {
  ApplyAutomationPackageRuleMutation, ApplyAutomationPackageRuleMutationVariables, ExportAutomationPackageQuery,
  ExportAutomationPackageQueryVariables, PlanAutomationPackageQuery, PlanAutomationPackageQueryVariables,
} from '@/gql/automation-packages/graphql';
import { serverErrorCode } from '@/i18n/signInError';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';

export type PackageExport = ExportAutomationPackageQuery['exportAutomationPackage'];
export type PackagePlan = PlanAutomationPackageQuery['planAutomationPackage'];
export type PackageAlarm = PackagePlan['alarms'][number];
export type PackageReading = PackagePlan['metrics'][number];
export type PackageBindings = PlanAutomationPackageQueryVariables['bindings'];
export type PackageApplied = ApplyAutomationPackageRuleMutation['applyAutomationPackageRule'];

const EXPORT = graphql(`
  query ExportAutomationPackage($profileToken: String!, $version: Int!, $ruleTokens: [String!]!, $label: String!, $revision: Int!) {
    exportAutomationPackage(profileToken: $profileToken, version: $version, ruleTokens: $ruleTokens, label: $label, revision: $revision) {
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
`);

const PLAN = graphql(`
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
`);

const APPLY = graphql(`
  mutation ApplyAutomationPackageRule($requestId: String!, $packageJson: String!, $bindings: AutomationPackageBindings!, $alarmKey: String!, $reviewedDigest: String!) {
    applyAutomationPackageRule(requestId: $requestId, packageJson: $packageJson, bindings: $bindings, alarmKey: $alarmKey, reviewedDigest: $reviewedDigest) {
      profileToken
      ruleToken
      replayed
      drifted
    }
  }
`);

export async function exportPackage(variables: ExportAutomationPackageQueryVariables, options?: RequestOptions): Promise<PackageExport> {
  return (await gql('device-management', EXPORT, variables, options)).exportAutomationPackage;
}

export async function planPackage(packageJson: string, bindings: PackageBindings, options?: RequestOptions): Promise<PackagePlan> {
  return (await gql('device-management', PLAN, { packageJson, bindings }, options)).planAutomationPackage;
}

/** Safe to repeat with the same arguments: a repeat answers with what the first call added. */
export async function applyPackageRule(variables: ApplyAutomationPackageRuleMutationVariables, options?: RequestOptions): Promise<PackageApplied> {
  return (await gql('device-management', APPLY, variables, options)).applyAutomationPackageRule;
}

/** How a service of the previous release refuses these operations. It ran nothing. */
const UNSERVED = [
  unservedField('Query', 'exportAutomationPackage'),
  unservedField('Query', 'planAutomationPackage'),
  unservedField('Mutation', 'applyAutomationPackageRule'),
];

const ANSWERED = ['FEATURE_SWITCHED_OFF', 'FORBIDDEN', 'NOT_A_PERSON', 'CONFLICT', 'BUSY', 'CHECK_UNAVAILABLE', 'UPGRADE_IN_PROGRESS'] as const;
export type PackageProblem = (typeof ANSWERED)[number];

/** The server's own refusal: this request wrote nothing. Undefined when no such answer came. */
export function packageProblem(err: unknown): PackageProblem | undefined {
  if (refusedAsUnserved(err, UNSERVED)) return 'UPGRADE_IN_PROGRESS';
  return ANSWERED.find((code) => code === serverErrorCode(err));
}

export type PackageOffer = 'on' | 'off' | 'upgrading';

/**
 * Whether this installation offers packages to the caller. Asked with version 0, which no profile
 * has: the server checks the switch and the caller's rights, then refuses the number and reads nothing.
 */
export async function packagesOffered(options?: RequestOptions): Promise<PackageOffer> {
  try {
    await exportPackage({ profileToken: '', version: 0, ruleTokens: [], label: '', revision: 1 }, options);
    return 'on';
  } catch (err) {
    const problem = packageProblem(err);
    if (problem === 'UPGRADE_IN_PROGRESS') return 'upgrading';
    if (problem === 'FEATURE_SWITCHED_OFF' || problem === 'FORBIDDEN' || problem === 'NOT_A_PERSON') return 'off';
    throw err;
  }
}
