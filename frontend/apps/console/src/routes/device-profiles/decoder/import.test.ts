// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Taking a whole document into the editor: every shipped example comes in whole and is saved
// back as the same document, and whatever the editor would lose is refused by name.
import { readFileSync, readdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { MAX_IMPORT_BYTES, importDocument, type ImportProblem } from './import';
import { buildDocument, undeclaredKeys, type EditorState } from './model';

// A helper taking the path as a variable: Vite rewrites a literal `new URL('./x', import.meta.url)`.
const at = (rel: string) => fileURLToPath(new URL(rel, import.meta.url));
const EXAMPLES = '../../../../../../../examples/decoders';
const names = readdirSync(at(EXAMPLES), { withFileTypes: true }).filter((e) => e.isDirectory()).map((e) => e.name);

function stateOf(source: string): EditorState {
  const imported = importDocument(source);
  if (!imported.ok) throw new Error(JSON.stringify(imported.problem));
  return imported.state;
}
const problemOf = (doc: unknown): ImportProblem | null => {
  const imported = importDocument(typeof doc === 'string' ? doc : JSON.stringify(doc));
  return imported.ok ? null : imported.problem;
};

const valid = () => ({
  kind: 'CEL', envVersion: 1, input: 'FRAME',
  sections: [{ name: 'a', outputs: [{ key: 't', expr: 'u8(frame, 0)' }] }],
  vectors: [{ name: 'v', input: { frameHex: '01', fPort: 2 }, expect: { t: 1 } }],
});

describe('the shipped example decoders', () => {
  it('are all found', () => {
    expect(names.length).toBeGreaterThanOrEqual(12);
  });

  it.each(names)('%s imports and serialises back to an equal document', (name) => {
    const source = readFileSync(at(`${EXAMPLES}/${name}/decoder.json`), 'utf8');
    const original = JSON.parse(source);
    const state = stateOf(source);
    expect(state.vectors).toHaveLength(original.vectors.length);
    const built = buildDocument(state);
    expect(built.issues).toEqual([]);
    // The console adds its own field table, which the platform never reads.
    const { table: _, ...document } = built.document!;
    expect(document).toEqual(original);
  });
});

describe('a document the editor cannot hold', () => {
  it('is accepted when it is the plain one the refusals below start from', () => {
    expect(problemOf(valid())).toBeNull();
  });

  it.each([
    ['top', (d: any) => { d.unit = 'V'; }, 'unit'],
    ['section', (d: any) => { d.sections[0].fPort = 2; }, 'sections[0].fPort'],
    ['row', (d: any) => { d.sections[0].outputs[0].unit = 'V'; }, 'sections[0].outputs[0].unit'],
    ['a row that is both kinds', (d: any) => { d.sections[0].outputs[0] = { map: 'm', maxKeys: 2, key: 't' }; }, 'sections[0].outputs[0].key'],
    ['vector', (d: any) => { d.vectors[0].note = 'x'; }, 'vectors[0].note'],
    ['vector input', (d: any) => { d.vectors[0].input.port = 2; }, 'vectors[0].input.port'],
  ])('refuses an unknown member: %s', (_, change, path) => {
    const doc = valid();
    change(doc);
    expect(problemOf(doc)).toEqual({ code: 'unknownMember', path });
  });

  it.each([
    ['another input', (d: any) => { d.input = 'TEXT'; }, 'input'],
    ['outputs on an ignore section', (d: any) => { d.sections[0].ignore = true; }, 'sections[0].outputs'],
    ['a text expectation', (d: any) => { d.vectors[0].expect.t = '1'; }, 'vectors[0].expect.t'],
    ['an integer a double cannot hold', (d: any) => { d.vectors[0].expect.t = 2 ** 60; }, 'vectors[0].expect.t'],
    ['two inputs on one vector', (d: any) => { d.vectors[0].input.frameBase64 = 'AQ=='; }, 'vectors[0].input'],
    ['no input on a vector', (d: any) => { delete d.vectors[0].input.frameHex; }, 'vectors[0].input'],
    ['a null condition', (d: any) => { d.sections[0].when = null; }, 'sections[0].when'],
  ])('refuses a value it would change: %s', (_, change, path) => {
    const doc = valid();
    change(doc);
    expect(problemOf(doc)).toEqual({ code: 'badValue', path });
  });

  it('refuses what is missing rather than filling it in', () => {
    const { envVersion: _, ...noVersion } = valid();
    expect(problemOf(noVersion)).toEqual({ code: 'missing', path: 'envVersion' });
    const map = valid() as any;
    map.sections[0].outputs = [{ map: 'lpp.decode(frame)' }];
    expect(problemOf(map)).toEqual({ code: 'missing', path: 'sections[0].outputs[0].maxKeys' });
  });

  it('says what it was given when that is not a CEL document', () => {
    expect(problemOf('{"kind": "CEL"')).toEqual({ code: 'notJson' });
    expect(problemOf('[]')).toEqual({ code: 'notObject' });
    expect(problemOf({ kind: 'WASM', module: 'x' })).toEqual({ code: 'unsupportedKind', kind: 'WASM' });
    expect(problemOf(' '.repeat(MAX_IMPORT_BYTES + 1))).toEqual({ code: 'tooLarge' });
  });
});

describe('undeclaredKeys', () => {
  it('names each written key once, leaving out ignore sections and map rows', () => {
    const state = stateOf(JSON.stringify({
      ...valid(),
      sections: [
        { name: 'a', outputs: [{ key: 'x', expr: '1' }, { key: 't', expr: '1' }, { map: 'm', maxKeys: 2 }] },
        { name: 'b', outputs: [{ key: 'x', expr: '2' }, { key: 'y', expr: '2' }] },
        { name: 'c', ignore: true },
      ],
    }));
    expect(undeclaredKeys(state, ['t'])).toEqual(['x', 'y']);
  });
});
