// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The explorer's local checks: what has to be true of a document before it is sent.
//
// 🔴 THE SERVER STILL DECIDES. Every check here is a re-statement of what the area would
// refuse anyway, made against the published schema so the answer comes before the
// request instead of after it. It refuses; it never rewrites. And because it refuses
// rather than warns, a document that fails here is never dispatched at all — not sent
// "to see what the server says", which is the habit that turns a local validator into
// decoration.

import { GraphQLError, Kind, parse, validate, visit, type DocumentNode, type GraphQLSchema } from 'graphql';

export interface Problem {
  message: string;
  line?: number;
  column?: number;
}

/** Why a document was refused locally. Each has its own sentence in the explorer catalog. */
export type Refusal = 'empty' | 'syntax' | 'invalid' | 'multipleOperations' | 'subscription' | 'introspection';

export type DocumentCheck =
  | { ok: true; document: DocumentNode; operation: 'query' | 'mutation' }
  | { ok: false; refusal: Refusal; problems: Problem[] };

function problemsOf(errors: readonly GraphQLError[]): Problem[] {
  return errors.map((e) => ({ message: e.message, line: e.locations?.[0]?.line, column: e.locations?.[0]?.column }));
}

/** The root fields that ask a server to describe its own schema. */
const INTROSPECTION_FIELDS = new Set(['__schema', '__type']);

/**
 * Checks `text` against `schema`. `ok` means the explorer may send it: it parses, the
 * validator finds nothing, it holds exactly one operation, that operation is a query or a
 * mutation (a subscription needs a socket this request path does not open), and it asks
 * nothing of the schema itself — the schema is already here, read from the published SDL,
 * and introspection is disabled by default on an instance anyway.
 */
export function checkDocument(schema: GraphQLSchema, text: string): DocumentCheck {
  if (text.trim() === '') return { ok: false, refusal: 'empty', problems: [] };
  let document: DocumentNode;
  try {
    document = parse(text);
  } catch (err) {
    if (err instanceof GraphQLError) return { ok: false, refusal: 'syntax', problems: problemsOf([err]) };
    throw err;
  }
  const errors = validate(schema, document);
  if (errors.length > 0) return { ok: false, refusal: 'invalid', problems: problemsOf(errors) };

  const operations = document.definitions.filter((d) => d.kind === Kind.OPERATION_DEFINITION);
  if (operations.length !== 1) return { ok: false, refusal: 'multipleOperations', problems: [] };
  const operation = operations[0].operation;
  if (operation === 'subscription') return { ok: false, refusal: 'subscription', problems: [] };

  const introspection: Problem[] = [];
  visit(document, {
    Field(node) {
      if (INTROSPECTION_FIELDS.has(node.name.value)) {
        introspection.push({ message: node.name.value, line: node.loc?.startToken.line, column: node.loc?.startToken.column });
      }
    },
  });
  if (introspection.length > 0) return { ok: false, refusal: 'introspection', problems: introspection };

  return { ok: true, document, operation };
}

export type VariablesCheck = { ok: true; value: Record<string, unknown> } | { ok: false };

/** The variables editor's text as a JSON object; blank means none. */
export function parseVariables(text: string): VariablesCheck {
  if (text.trim() === '') return { ok: true, value: {} };
  try {
    const value: unknown = JSON.parse(text);
    if (value && typeof value === 'object' && !Array.isArray(value)) return { ok: true, value: value as Record<string, unknown> };
  } catch {
    // fall through
  }
  return { ok: false };
}
