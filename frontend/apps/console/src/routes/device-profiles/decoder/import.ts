// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Taking a whole decoder document into the editor.
//
// parseDocument is lenient on purpose: it reads what the server already accepted, and drops or
// defaults what it does not know. A pasted document has not been accepted by anything, so it is
// checked member by member first: whatever the editor would drop, change or default is refused
// by name, and nothing is imported.

import { INPUT_KINDS, VECTOR_INPUT_KINDS, parseDocument, type EditorState } from './model';

/** A decoder document is at most 32 KiB once stored; this only keeps a wrong file out of the page. */
export const MAX_IMPORT_BYTES = 1 << 20;

export type ImportProblem =
  | { code: 'notJson' | 'notObject' | 'tooLarge' }
  | { code: 'unsupportedKind'; kind: string }
  | { code: 'unknownMember' | 'badValue' | 'missing'; path: string };

export type Imported = { ok: true; state: EditorState } | { ok: false; problem: ImportProblem };

type Check = (value: unknown, path: string) => ImportProblem | null;

const isObj = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === 'object' && !Array.isArray(v);
const bad = (path: string): ImportProblem => ({ code: 'badValue', path });
const is = (ok: (v: unknown) => boolean): Check => (v, path) => (ok(v) ? null : bad(path));

const text = is((v) => typeof v === 'string');
const flag = is((v) => typeof v === 'boolean');
// A number the editor writes back as it read it: finite, and no integer past what a double holds.
const number = is((v) => typeof v === 'number' && Number.isFinite(v) && (!Number.isInteger(v) || Number.isSafeInteger(v)));
const count = is((v) => typeof v === 'number' && Number.isSafeInteger(v) && v >= 0);

const list = (item: Check): Check => (v, path) => {
  if (!Array.isArray(v)) return bad(path);
  for (let i = 0; i < v.length; i++) {
    const problem = item(v[i], `${path}[${i}]`);
    if (problem) return problem;
  }
  return null;
};

const record = (item: Check): Check => (v, path) => {
  if (!isObj(v)) return bad(path);
  for (const [key, value] of Object.entries(v)) {
    const problem = item(value, `${path}.${key}`);
    if (problem) return problem;
  }
  return null;
};

/** An object with exactly these members, the required ones present. */
const shape = (members: Record<string, Check>, required: string[] = []): Check => (v, path) => {
  if (!isObj(v)) return bad(path);
  const at = (key: string) => (path === '' ? key : `${path}.${key}`);
  for (const [key, value] of Object.entries(v)) {
    if (!Object.prototype.hasOwnProperty.call(members, key)) return { code: 'unknownMember', path: at(key) };
    const problem = members[key](value, at(key));
    if (problem) return problem;
  }
  const absent = required.find((key) => !Object.prototype.hasOwnProperty.call(v, key));
  return absent === undefined ? null : { code: 'missing', path: at(absent) };
};

const scalarRow = shape({ key: text, expr: text, when: text }, ['key', 'expr']);
const mapRow = shape({ map: text, prefix: text, maxKeys: count, when: text }, ['map', 'maxKeys']);
const output: Check = (v, path) => (isObj(v) && 'map' in v ? mapRow : scalarRow)(v, path);

const section: Check = (v, path) => {
  const problem = shape({ name: text, when: text, ignore: flag, outputs: list(output) }, ['name'])(v, path);
  if (problem) return problem;
  // An ignore section is saved without outputs, so any it carried would be lost.
  const s = v as { ignore?: boolean; outputs?: unknown[] };
  return s.ignore && s.outputs && s.outputs.length > 0 ? bad(`${path}.outputs`) : null;
};

const vectorInput: Check = (v, path) => {
  const object = is(isObj);
  const problem = shape({
    frameHex: text, frameBase64: text, json: object, decoded: object, fPort: count, fCnt: count, link: record(number),
  })(v, path);
  if (problem) return problem;
  // The editor holds one input per vector.
  return VECTOR_INPUT_KINDS.filter((kind) => kind in (v as object)).length === 1 ? null : bad(path);
};

const decoderDocument = shape(
  {
    kind: text,
    envVersion: count,
    input: is((v) => (INPUT_KINDS as readonly unknown[]).includes(v)),
    let: list(shape({ name: text, expr: text }, ['name', 'expr'])),
    sections: list(section),
    vectors: list(shape({ name: text, input: vectorInput, expect: record(number) }, ['name', 'input'])),
    // The field table this console stores beside the expressions; a row it does not bear out
    // comes in as an expression.
    table: is(isObj),
  },
  ['kind', 'envVersion', 'input', 'sections'],
);

/** Reads a pasted or chosen document into editor state, or says why the editor cannot hold it. */
export function importDocument(source: string): Imported {
  if (new TextEncoder().encode(source).length > MAX_IMPORT_BYTES) return { ok: false, problem: { code: 'tooLarge' } };
  let doc: unknown;
  try {
    doc = JSON.parse(source);
  } catch {
    return { ok: false, problem: { code: 'notJson' } };
  }
  if (!isObj(doc)) return { ok: false, problem: { code: 'notObject' } };
  // First, so another engine's document is named as that and not by its first unfamiliar member.
  if (typeof doc.kind === 'string' && doc.kind !== 'CEL') return { ok: false, problem: { code: 'unsupportedKind', kind: doc.kind } };
  const problem = decoderDocument(doc, '');
  if (problem) return { ok: false, problem };
  const parsed = parseDocument(source);
  return parsed.ok ? { ok: true, state: parsed.state } : { ok: false, problem: { code: 'notJson' } };
}
