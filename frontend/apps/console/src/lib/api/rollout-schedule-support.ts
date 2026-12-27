// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Rollout and assignment documents that also select the start time and the maintenance window. During
// a rolling upgrade a pod of the previous release refuses such a document as a whole, so it is sent
// again without those fields: the pages then show the rollout without its schedule. That is safe for a
// mutation too, because a refused document executed nothing.

import { gql, type TypedDocument } from '@devicechain/client';
// Not part of the dashboards package's published surface: this is the transport helper behind its
// own fallbacks and is deliberately not a public export of @devicechain/dashboards.
import { SchemaFallback } from '../../../../../packages/dashboards/src/internal/schema-fallback';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';

const FIELDS: [type: string, field: string][] = [
  ['UpdateRollout', 'startAt'],
  ['UpdateRollout', 'window'],
  ['UpdateRollout', 'waitingUntil'],
  ['UpdateRolloutTarget', 'notBefore'],
  ['UpdateAssignment', 'installWindow'],
];
const REFUSALS = FIELDS.map(([type, field]) => unservedField(type, field));
// Each field on its own line, with its block up to the brace at the same indentation.
const SELECTIONS = FIELDS.map(([, field]) => new RegExp(`^( *)${field}(?: \\{\\n[\\s\\S]*?^\\1\\})?\\n`, 'gm'));

const schedules = new SchemaFallback();

/** Forget what was learned about the service. */
export function resetScheduleSupport(): void {
  schedules.reset();
}

/** The document without the schedule fields. */
export function withoutSchedule(document: string): string {
  return SELECTIONS.reduce((text, field) => text.replace(field, ''), document);
}

/** Run a document that selects schedule fields; a service without them answers without them. */
export function gqlWithSchedule<TResult, TVariables extends Record<string, unknown>>(
  document: TypedDocument<TResult, TVariables>,
  variables: TVariables,
): Promise<TResult> {
  const send = gql as (area: 'update-management', d: TypedDocument<TResult, TVariables>, v: TVariables) => Promise<TResult>;
  return schedules.read(
    () => send('update-management', document, variables),
    () => send('update-management', withoutSchedule(document.toString()) as unknown as TypedDocument<TResult, TVariables>, variables),
    (err) => refusedAsUnserved(err, REFUSALS),
  );
}
