// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Schema-driven completion for the API explorer, from the PUBLISHED schema alone.
//
// A deliberately small engine rather than an editor framework: the explorer's editor is
// the kit's textarea, and what it needs from completion is "what may I type here" in the
// handful of positions a GraphQL document has — a field of the enclosing selection set,
// an argument of the field or directive whose parentheses are open, an input field or an
// enum value inside an argument, a type after `on` or in a variable definition, and the
// operation keywords at the top level. It walks the text BEFORE the cursor with a tolerant
// tokenizer, because the document is unfinished by definition while someone is typing it;
// a real parser would refuse exactly the documents completion exists for.
//
// It never asks a server. Everything it knows is in the GraphQLSchema built from the SDL
// the docs site publishes.

import {
  getNamedType,
  isAbstractType,
  isCompositeType,
  isEnumType,
  isInputObjectType,
  isInputType,
  isInterfaceType,
  isListType,
  isNonNullType,
  isObjectType,
  isScalarType,
  type GraphQLArgument,
  type GraphQLInputType,
  type GraphQLNamedType,
  type GraphQLSchema,
} from 'graphql';

export type SuggestionKind = 'field' | 'argument' | 'keyword' | 'type' | 'value' | 'directive';

export interface Suggestion {
  /** What is inserted. */
  label: string;
  /** A muted second column: the field's or argument's type. */
  detail?: string;
  kind: SuggestionKind;
}

export interface Completion {
  /** The span the accepted suggestion replaces: the partial word at the cursor. */
  from: number;
  to: number;
  items: Suggestion[];
}

interface Tok {
  kind: 'name' | 'punct' | 'var' | 'value';
  value: string;
}

const NAME_CHAR = /[_A-Za-z0-9]/;
const PUNCT = new Set(['{', '}', '(', ')', '[', ']', ':', '=', '@', '!', '|', '&', '$']);

/**
 * The tokens of `text`, or null when it ends inside a string or a comment — no completion
 * is offered there. Commas are whitespace in GraphQL and are dropped like it.
 */
export function tokenize(text: string): Tok[] | null {
  const out: Tok[] = [];
  let i = 0;
  while (i < text.length) {
    const c = text[i];
    if (c === ' ' || c === '\t' || c === '\n' || c === '\r' || c === ',' || c === '﻿') {
      i++;
    } else if (c === '#') {
      const nl = text.indexOf('\n', i);
      if (nl === -1) return null;
      i = nl + 1;
    } else if (text.startsWith('"""', i)) {
      const end = text.indexOf('"""', i + 3);
      if (end === -1) return null;
      out.push({ kind: 'value', value: 'string' });
      i = end + 3;
    } else if (c === '"') {
      let j = i + 1;
      while (j < text.length && text[j] !== '"' && text[j] !== '\n') j += text[j] === '\\' ? 2 : 1;
      if (j >= text.length || text[j] === '\n') return null;
      out.push({ kind: 'value', value: 'string' });
      i = j + 1;
    } else if (text.startsWith('...', i)) {
      out.push({ kind: 'punct', value: '...' });
      i += 3;
    } else if (c === '$') {
      let j = i + 1;
      while (j < text.length && NAME_CHAR.test(text[j])) j++;
      out.push({ kind: 'var', value: text.slice(i + 1, j) });
      i = j;
    } else if (/[-0-9]/.test(c)) {
      let j = i + 1;
      while (j < text.length && /[0-9.eE+-]/.test(text[j])) j++;
      out.push({ kind: 'value', value: 'number' });
      i = j;
    } else if (NAME_CHAR.test(c)) {
      let j = i + 1;
      while (j < text.length && NAME_CHAR.test(text[j])) j++;
      out.push({ kind: 'name', value: text.slice(i, j) });
      i = j;
    } else if (PUNCT.has(c)) {
      out.push({ kind: 'punct', value: c });
      i++;
    } else {
      i++;
    }
  }
  return out;
}

type Frame =
  | { k: 'sel'; type: GraphQLNamedType | null; lastName: string | null; directive: string | null; afterAt: boolean }
  | { k: 'args'; args: readonly GraphQLArgument[] | null; current: GraphQLInputType | null; used: Set<string> }
  | { k: 'object'; type: GraphQLNamedType | null; current: GraphQLInputType | null; used: Set<string> }
  | { k: 'list'; item: GraphQLInputType | null }
  | { k: 'vardefs' };

function fieldsOf(type: GraphQLNamedType | null) {
  return type && (isObjectType(type) || isInterfaceType(type)) ? type.getFields() : null;
}

function listItem(type: GraphQLInputType | null): GraphQLInputType | null {
  if (!type) return null;
  const t = isNonNullType(type) ? type.ofType : type;
  return isListType(t) ? (t.ofType as GraphQLInputType) : null;
}

function rootFor(schema: GraphQLSchema, keyword: string): GraphQLNamedType | null {
  if (keyword === 'mutation') return schema.getMutationType() ?? null;
  if (keyword === 'subscription') return schema.getSubscriptionType() ?? null;
  return schema.getQueryType() ?? null;
}

function valuesFor(type: GraphQLInputType | null): Suggestion[] {
  if (!type) return [];
  const named = getNamedType(type);
  if (isEnumType(named)) {
    return named.getValues().map((v) => ({ label: v.name, detail: named.name, kind: 'value' as const }));
  }
  if (isScalarType(named) && named.name === 'Boolean') {
    return ['true', 'false'].map((label) => ({ label, detail: 'Boolean', kind: 'value' as const }));
  }
  return [];
}

const OPERATION_KEYWORDS: Suggestion[] = ['query', 'mutation', 'fragment'].map((label) => ({
  label,
  kind: 'keyword' as const,
}));

/** The completion at `cursor`, or null where none applies (inside a string, a comment, a value). */
export function complete(schema: GraphQLSchema, text: string, cursor: number): Completion | null {
  let from = cursor;
  while (from > 0 && NAME_CHAR.test(text[from - 1])) from--;
  let to = cursor;
  while (to < text.length && NAME_CHAR.test(text[to])) to++;
  const prefix = text.slice(from, cursor);
  // A number is not the start of a name.
  if (/^[0-9]/.test(prefix)) return null;

  const toks = tokenize(text.slice(0, from));
  if (!toks) return null;
  // A name straight after `$` is a variable name, which the document itself declares.
  if (from > 0 && text[from - 1] === '$') return null;

  const stack: Frame[] = [];
  let pending: GraphQLNamedType | null | undefined; // the type the next `{` opens
  let typeConditionNext = false; // the previous token was `on`
  let prev: Tok | undefined;

  for (const tok of toks) {
    const top: Frame | undefined = stack[stack.length - 1];
    const v = tok.value;
    if (!top || top.k === 'sel') {
      if (tok.kind === 'name') {
        if (typeConditionNext) {
          pending = schema.getType(v) ?? null;
          typeConditionNext = false;
        } else if (v === 'on' && (!top || prev?.value === '...')) {
          typeConditionNext = true;
        } else if (!top) {
          if (v === 'query' || v === 'mutation' || v === 'subscription') pending = rootFor(schema, v);
        } else if (top.afterAt) {
          top.directive = v;
          top.afterAt = false;
        } else if (prev?.value !== '...') {
          top.lastName = v;
          top.directive = null;
        }
      } else if (v === '@' && top) {
        top.afterAt = true;
      } else if (v === '(') {
        if (!top) stack.push({ k: 'vardefs' });
        else if (top.directive && prev?.kind === 'name' && prev.value === top.directive) {
          stack.push({ k: 'args', args: schema.getDirective(top.directive)?.args ?? null, current: null, used: new Set() });
        } else {
          const field = top.lastName ? fieldsOf(top.type)?.[top.lastName] : undefined;
          stack.push({ k: 'args', args: field?.args ?? null, current: null, used: new Set() });
        }
      } else if (v === '{') {
        let type: GraphQLNamedType | null;
        if (pending !== undefined) type = pending;
        else if (!top) type = schema.getQueryType() ?? null;
        else if (prev?.value === '...') type = top.type;
        else {
          const field = top.lastName ? fieldsOf(top.type)?.[top.lastName] : undefined;
          type = field ? getNamedType(field.type) : null;
        }
        pending = undefined;
        stack.push({ k: 'sel', type, lastName: null, directive: null, afterAt: false });
      } else if (v === '}' && top) {
        stack.pop();
      }
    } else if (top.k === 'args' || top.k === 'object') {
      const isValue = prev?.value === ':';
      if (tok.kind === 'name' && !isValue) {
        top.used.add(v);
        if (top.k === 'args') top.current = top.args?.find((a) => a.name === v)?.type ?? null;
        else {
          const t = top.type;
          top.current = t && isInputObjectType(t) ? (t.getFields()[v]?.type ?? null) : null;
        }
      } else if (v === '{') {
        stack.push({ k: 'object', type: top.current ? getNamedType(top.current) : null, current: null, used: new Set() });
      } else if (v === '[') {
        stack.push({ k: 'list', item: listItem(top.current) });
      } else if ((v === ')' && top.k === 'args') || (v === '}' && top.k === 'object')) {
        stack.pop();
      }
    } else if (top.k === 'list') {
      if (v === '{') stack.push({ k: 'object', type: top.item ? getNamedType(top.item) : null, current: null, used: new Set() });
      else if (v === '[') stack.push({ k: 'list', item: listItem(top.item) });
      else if (v === ']') stack.pop();
    } else if (top.k === 'vardefs') {
      if (v === ')') stack.pop();
    }
    prev = tok;
  }

  const items = suggestions(schema, stack[stack.length - 1], prev, typeConditionNext);
  const p = prefix.toLowerCase();
  const starts = items.filter((s) => s.label.toLowerCase().startsWith(p));
  const contains = p ? items.filter((s) => !s.label.toLowerCase().startsWith(p) && s.label.toLowerCase().includes(p)) : [];
  const matched = [...starts, ...contains].filter((s) => s.label !== prefix);
  return { from, to, items: matched };
}

function suggestions(schema: GraphQLSchema, top: Frame | undefined, prev: Tok | undefined, typeConditionNext: boolean): Suggestion[] {
  const isValue = prev?.value === ':';
  if (!top) {
    if (typeConditionNext) return compositeTypes(schema, null);
    if (!prev || prev.value === '}') return OPERATION_KEYWORDS;
    return [];
  }
  switch (top.k) {
    case 'sel': {
      if (typeConditionNext) return compositeTypes(schema, top.type);
      if (prev?.value === '...') return [{ label: 'on', kind: 'keyword' }];
      if (top.afterAt) {
        return schema
          .getDirectives()
          .filter((d) => d.locations.some((l) => l === 'FIELD' || l === 'QUERY' || l === 'MUTATION' || l === 'INLINE_FRAGMENT' || l === 'FRAGMENT_SPREAD'))
          .map((d) => ({ label: d.name, kind: 'directive' as const }));
      }
      const typename: Suggestion = { label: '__typename', detail: 'String!', kind: 'field' };
      const fields = fieldsOf(top.type);
      if (!fields) return top.type && isAbstractType(top.type) ? [typename] : [];
      return [
        ...Object.values(fields).map((f) => ({ label: f.name, detail: String(f.type), kind: 'field' as const })),
        typename,
      ];
    }
    case 'args':
      if (isValue) return valuesFor(top.current);
      return (top.args ?? [])
        .filter((a) => !top.used.has(a.name))
        .map((a) => ({ label: a.name, detail: String(a.type), kind: 'argument' as const }));
    case 'object': {
      if (isValue) return valuesFor(top.current);
      const t = top.type;
      if (!t || !isInputObjectType(t)) return [];
      return Object.values(t.getFields())
        .filter((f) => !top.used.has(f.name))
        .map((f) => ({ label: f.name, detail: String(f.type), kind: 'argument' as const }));
    }
    case 'list':
      return valuesFor(top.item);
    case 'vardefs':
      if (!isValue) return [];
      return Object.values(schema.getTypeMap())
        .filter((t) => isInputType(t) && !t.name.startsWith('__'))
        .map((t) => ({ label: t.name, kind: 'type' as const }));
  }
}

function compositeTypes(schema: GraphQLSchema, within: GraphQLNamedType | null): Suggestion[] {
  const types =
    within && isAbstractType(within)
      ? [within, ...schema.getPossibleTypes(within)]
      : Object.values(schema.getTypeMap()).filter((t) => isCompositeType(t) && !t.name.startsWith('__'));
  return types.map((t) => ({ label: t.name, kind: 'type' as const }));
}
