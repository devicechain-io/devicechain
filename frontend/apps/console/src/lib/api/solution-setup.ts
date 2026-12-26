// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The event-processing side of "Set up a solution": it turns a recipe into the exact device bundle
// and tests its alarms. device-management creates that bundle (stageSolutionDevices).
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/event-processing';
import type { CompileSolutionQuery, DraftSolutionFromTextMutation } from '@/gql/event-processing/graphql';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';
import { STAGE_UNSERVED } from './solution-devices';

export type SolutionPlan = CompileSolutionQuery['compileSolution'];
export type SolutionCheck = SolutionPlan['checks'][number];
export type SolutionDiagnostic = SolutionPlan['diagnostics'][number];
export type SolutionDraft = DraftSolutionFromTextMutation['draftSolutionFromText'];

const COMPILE_SOLUTION = graphql(`
  query CompileSolution($recipeJson: String!) {
    compileSolution(recipeJson: $recipeJson) {
      deviceBundleJson
      checks {
        alarmKey
        expect
        value
        seconds
        passed
      }
      diagnostics {
        path
        code
      }
    }
  }
`);

export async function compileSolution(recipeJson: string): Promise<SolutionPlan> {
  return (await gql('event-processing', COMPILE_SOLUTION, { recipeJson })).compileSolution;
}

const DRAFT_SOLUTION = graphql(`
  mutation DraftSolutionFromText($text: String!) {
    draftSolutionFromText(text: $text) {
      status
      recipeJson
      question
      diagnostics {
        path
        code
      }
    }
  }
`);

/** Ask the tenant's AI model for a recipe. It creates nothing; the answer still has to be reviewed. */
export async function draftSolutionFromText(text: string): Promise<SolutionDraft> {
  return (await gql('event-processing', DRAFT_SOLUTION, { text })).draftSolutionFromText;
}

/** True when a service of the previous release answered: the upgrade has not finished. */
export function setupNotServedYet(err: unknown): boolean {
  return refusedAsUnserved(err, [
    unservedField('Query', 'compileSolution'),
    unservedField('Mutation', 'draftSolutionFromText'),
    STAGE_UNSERVED,
  ]);
}
