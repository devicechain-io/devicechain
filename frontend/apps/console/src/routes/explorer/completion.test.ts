// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Completion and the local document checks, against the PUBLISHED SDL the console ships
// (src/gql/published-sdl) and against a small schema that reaches every position the
// engine knows. No server is involved anywhere in this file, which is the point: the
// explorer's whole knowledge of a schema is the published file.

import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { buildSchema, getNamedType, isObjectType } from 'graphql';
import { complete, tokenize } from './completion';
import { checkDocument, parseVariables } from './document';

// The committed copy under public/, read the way the static server would serve it.
const SDL_DIR = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../public/published-sdl');
const PUBLISHED: Record<string, string> = Object.fromEntries(
  readdirSync(SDL_DIR).map((f) => [`/published-sdl/${f}`, readFileSync(path.join(SDL_DIR, f), 'utf8')]),
);

const published = (name: string) => {
  const hit = Object.entries(PUBLISHED).find(([p]) => p.endsWith(`/${name}.graphql`));
  if (!hit) throw new Error(`no published SDL named ${name}`);
  return buildSchema(hit[1]);
};

/** Completion labels at the `|` in `doc`. */
function at(schema: ReturnType<typeof buildSchema>, doc: string): string[] {
  const cursor = doc.indexOf('|');
  const text = doc.slice(0, cursor) + doc.slice(cursor + 1);
  return complete(schema, text, cursor)?.items.map((s) => s.label) ?? [];
}

const SMALL = buildSchema(`
  enum Color { RED GREEN }
  input Filter { color: Color, tags: [String!], nested: Filter }
  interface Node { id: ID! }
  type Device implements Node { id: ID! name: String color: Color owner: Owner }
  type Owner implements Node { id: ID! email: String }
  union Thing = Device | Owner
  type Query {
    devices(filter: Filter, first: Int, active: Boolean): [Device!]!
    thing(id: ID!): Thing
    node(id: ID!): Node
  }
  type Mutation { rename(id: ID!, name: String!): Device }
`);

describe('every published schema the console ships', () => {
  it('builds, and the set is the one the docs site publishes for the two console planes', () => {
    const names = Object.keys(PUBLISHED).map((p) => p.replace(/^.*\//, ''));
    expect(names.length).toBeGreaterThan(0);
    for (const [path, sdl] of Object.entries(PUBLISHED)) {
      expect(() => buildSchema(sdl), path).not.toThrow();
    }
    // The service plane is not mirrored: no console session holds that token.
    expect(names).not.toContain('ai-inference.graphql');
    expect(names).toContain('user-management-admin.graphql');
  });
});

describe('completion from the published SDL', () => {
  it('offers exactly the root query fields of the published device-state schema', () => {
    const schema = published('device-state');
    const want = Object.keys(schema.getQueryType()!.getFields());
    expect(want.length).toBeGreaterThan(0);
    expect(at(schema, '{ |')).toEqual([...want, '__typename']);
    expect(at(schema, 'query Q { |')).toEqual([...want, '__typename']);
  });

  it('narrows by the typed prefix and descends into the field type', () => {
    const schema = published('device-state');
    expect(at(schema, '{ deviceStatesByD|')).toEqual(['deviceStatesByDeviceToken']);
    const stateFields = Object.keys(
      (getNamedType(schema.getQueryType()!.getFields().deviceStatesByDeviceToken.type) as { getFields: () => object }).getFields(),
    );
    expect(at(schema, '{ deviceStatesByDeviceToken(deviceTokens: ["a"]) { |')).toEqual([...stateFields, '__typename']);
  });

  it('offers the arguments of the field whose parentheses are open, without repeating one', () => {
    const schema = published('device-state');
    expect(at(schema, '{ deviceStatesByDeviceToken(|')).toEqual(['deviceTokens']);
    expect(at(SMALL, '{ devices(first: 3, |')).toEqual(['filter', 'active']);
  });

  it('offers mutation fields after `mutation`', () => {
    const schema = published('device-state');
    const mutation = schema.getMutationType();
    if (!mutation) return;
    expect(at(schema, 'mutation { |')).toEqual([...Object.keys(mutation.getFields()), '__typename']);
  });
});

describe('completion positions', () => {
  it('top level: the operation keywords', () => {
    expect(at(SMALL, '|')).toEqual(['query', 'mutation', 'fragment']);
    expect(at(SMALL, 'mu|')).toEqual(['mutation']);
    expect(at(SMALL, '{ devices { id } }\n|')).toEqual(['query', 'mutation', 'fragment']);
  });

  it('values: enum values and booleans after a colon', () => {
    expect(at(SMALL, '{ devices(active: |')).toEqual(['true', 'false']);
    expect(at(SMALL, '{ devices(filter: { color: |')).toEqual(['RED', 'GREEN']);
    expect(at(SMALL, '{ devices(filter: { nested: { |')).toEqual(['color', 'tags', 'nested']);
    expect(at(SMALL, '{ devices(filter: { color: RED, |')).toEqual(['tags', 'nested']);
  });

  it('a value block does not end the selection set it sits in', () => {
    expect(at(SMALL, '{ devices(filter: { color: RED }) { |')).toEqual(['id', 'name', 'color', 'owner', '__typename']);
    expect(at(SMALL, '{ devices(filter: { tags: ["a", "b"] }) { owner { |')).toEqual(['id', 'email', '__typename']);
  });

  it('abstract types: __typename and type conditions', () => {
    expect(at(SMALL, '{ thing(id: 1) { |')).toEqual(['__typename']);
    expect(at(SMALL, '{ thing(id: 1) { ... |')).toEqual(['on']);
    expect(at(SMALL, '{ thing(id: 1) { ... on |')).toEqual(['Thing', 'Device', 'Owner']);
    expect(at(SMALL, '{ thing(id: 1) { ... on Owner { |')).toEqual(['id', 'email', '__typename']);
    expect(at(SMALL, '{ node(id: 1) { |')).toEqual(['id', '__typename']);
  });

  it('aliases resolve to the aliased field', () => {
    expect(at(SMALL, '{ d: devices { |')).toEqual(['id', 'name', 'color', 'owner', '__typename']);
  });

  it('variable definitions: input types after the colon', () => {
    const got = at(SMALL, 'query Q($f: |');
    expect(got).toContain('Filter');
    expect(got).toContain('Color');
    expect(got).not.toContain('Device');
  });

  it('directives after @, and their arguments', () => {
    expect(at(SMALL, '{ devices @|')).toEqual(expect.arrayContaining(['include', 'skip']));
    expect(at(SMALL, '{ devices @include(|')).toEqual(['if']);
  });

  it('nothing inside a string, a comment or after $', () => {
    expect(at(SMALL, '{ devices(filter: { tags: ["a|')).toEqual([]);
    expect(at(SMALL, '# a comment |')).toEqual([]);
    expect(at(SMALL, 'query Q($|')).toEqual([]);
    expect(tokenize('"open')).toBeNull();
  });

  it('a field of an unknown type offers nothing rather than guessing', () => {
    expect(at(SMALL, '{ nope { |')).toEqual([]);
  });

  it('replaces the whole word under the cursor', () => {
    const text = '{ devi }';
    const c = complete(SMALL, text, 6)!;
    expect([c.from, c.to]).toEqual([2, 6]);
    const mid = complete(SMALL, '{ devXces }', 5)!;
    expect([mid.from, mid.to]).toEqual([2, 9]);
  });
});

describe('the local document check', () => {
  it('accepts one valid query or mutation', () => {
    const q = checkDocument(SMALL, '{ devices { id name } }');
    expect(q.ok && q.operation).toBe('query');
    const m = checkDocument(SMALL, 'mutation { rename(id: 1, name: "x") { id } }');
    expect(m.ok && m.operation).toBe('mutation');
  });

  it('refuses, with a located problem, what the schema does not define', () => {
    const r = checkDocument(SMALL, '{ devices { nope } }');
    expect(r.ok).toBe(false);
    if (r.ok) return;
    expect(r.refusal).toBe('invalid');
    expect(r.problems[0]).toMatchObject({ line: 1, column: 13 });
    expect(r.problems[0].message).toMatch(/nope/);
  });

  it('refuses a syntax error, an empty document, two operations and a subscription', () => {
    expect(checkDocument(SMALL, '{ devices { id }')).toMatchObject({ ok: false, refusal: 'syntax' });
    expect(checkDocument(SMALL, '  ')).toMatchObject({ ok: false, refusal: 'empty' });
    expect(checkDocument(SMALL, 'query A { devices { id } } query B { devices { id } }')).toMatchObject({
      ok: false,
      refusal: 'multipleOperations',
    });
    const withSub = buildSchema('type Query { a: Int } type Subscription { tick: Int }');
    expect(checkDocument(withSub, 'subscription { tick }')).toMatchObject({ ok: false, refusal: 'subscription' });
  });

  it('refuses introspection, which the published schema makes unnecessary', () => {
    expect(checkDocument(SMALL, '{ __schema { types { name } } }')).toMatchObject({ ok: false, refusal: 'introspection' });
    expect(checkDocument(SMALL, '{ __type(name: "Device") { name } }')).toMatchObject({ ok: false, refusal: 'introspection' });
    expect(checkDocument(SMALL, '{ devices { __typename } }').ok).toBe(true);
  });

  it('variables: blank or a JSON object', () => {
    expect(parseVariables('')).toEqual({ ok: true, value: {} });
    expect(parseVariables('{"a": 1}')).toEqual({ ok: true, value: { a: 1 } });
    expect(parseVariables('[1]').ok).toBe(false);
    expect(parseVariables('{').ok).toBe(false);
  });

  it('the published schemas check a real document', () => {
    const schema = published('device-state');
    const root = schema.getQueryType()!.getFields();
    const name = Object.keys(root).find((n) => {
      const f = root[n];
      return isObjectType(getNamedType(f.type)) && f.args.every((a) => !String(a.type).endsWith('!'));
    });
    if (!name) return;
    expect(checkDocument(schema, `{ ${name} { __typename } }`).ok).toBe(true);
  });
});
