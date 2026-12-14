// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Tests for the schema publishing pipeline: the sanitizer, the gate over its
// output, and the floors under discovery.
//
// Run with `npm run test:schema` (node --test). The docs build runs the generator,
// not this file — so a build alone proves the pipeline produced SOMETHING, and only
// these prove it produced the right thing and that the gates can still fail.

import test from 'node:test';
import assert from 'node:assert/strict';
import {
  readFileSync, existsSync, mkdtempSync, mkdirSync, writeFileSync, rmSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { sanitizeSdl, sanitizeText, hasCitation } from './sanitize.mjs';
import { scan } from './gate.mjs';
import {
  REPO, SITE, CANONICAL, GenerateError, discover, reconcile, resolve, buildArtifacts,
  discoverDevice, reconcileDevice, buildDeviceArtifacts,
} from './generate-schema.mjs';
import {
  SCHEMAS, REQUIRED_OUTPUTS, SCHEMA_EXTENSION, REFUSED_SCHEMA_EXTENSIONS, DEVICE_SCHEMAS,
} from './schemas.manifest.mjs';

const clean = (s) => sanitizeText(s);
const DECISION_PREFIX = 'ADR';

function decisionRef(number) {
  return `${DECISION_PREFIX}-${String(number).padStart(3, '0')}`;
}

// ---------------------------------------------------------------------------
// The sanitizer, against the forms that are actually in the tree.
// ---------------------------------------------------------------------------

test('strips the citation and keeps the sentence, in every form the corpus uses', () => {
  const cases = [
    // trailing parenthetical — the naive strip leaves "… ()."
    [`A persisted, lifecycle-tracked command to a device (${decisionRef(12)}).`,
      'A persisted, lifecycle-tracked command to a device.'],
    // compound, slash-separated: nothing but citations inside, so the aside goes
    [`A DETECT rule declared on a device profile (${decisionRef(51)} / ${decisionRef(53)} §5 / ${decisionRef(45)}). The rule`,
      'A DETECT rule declared on a device profile. The rule'],
    // slash-compact numbering
    [`A uniform (type, token) reference to an entity (${decisionRef(13)}/044), returned from a query.`,
      'A uniform (type, token) reference to an entity, returned from a query.'],
    // attributive, mid-sentence
    [`The compiled predicate's static worst-case cost (the ${decisionRef(23)} gate cleared) — null.`,
      'The compiled predicate\'s static worst-case cost (the gate cleared) — null.'],
    // em-dash lead-in before terminal punctuation
    [`Admin (instance-scoped) GraphQL API — ${decisionRef(33)}.`, 'Admin (instance-scoped) GraphQL API.'],
    // block opening on its own citation
    [`(${decisionRef(33)}). Identities, memberships and tenants.`, 'Identities, memberships and tenants.'],
    // prose inside the aside survives; only the citation leaves
    [`A globally-defined, named bundle of authorities (${decisionRef(8)} RBAC / ${decisionRef(33)}). Scope`,
      'A globally-defined, named bundle of authorities (RBAC). Scope'],
    [`An immutable published snapshot of a definition (${decisionRef(39)} versioning).`,
      'An immutable published snapshot of a definition (versioning).'],
    [`(a CEL selector over member-entity facet attributes — ${decisionRef(61)} G3).`,
      '(a CEL selector over member-entity facet attributes).'],
    // aside left dangling on a preposition goes whole
    [`AI Inference ADMIN GraphQL Schema (${decisionRef(56)} §4, re-homed by ${decisionRef(65)})`,
      'AI Inference ADMIN GraphQL Schema'],
    // a coordinate reached through "/" and through "," — both orphan without it
    [`classification facet (${decisionRef(61)} G2 / SD-5). It declares which keys are facets`,
      'classification facet. It declares which keys are facets'],
    [`Streams a device profile's DETECT detections as they fire (${decisionRef(37)} / ${decisionRef(57)}, slice 7c):`,
      'Streams a device profile\'s DETECT detections as they fire:'],
    // a coordinate opening an aside, with no number anywhere near it
    ['The outcome of compiling one automation canvas (slice 9a).',
      'The outcome of compiling one automation canvas.'],
    ['One canvas node\'s disposition for a single firing (slice 9e node trace).',
      'One canvas node\'s disposition for a single firing (node trace).'],
    ['reserved for when state-budget enforcement lands (slice 6c-2 — unbuilt today)',
      'reserved for when state-budget enforcement lands (unbuilt today)'],
    ['re-marshals to identical canonical bytes (§3.2); the two surfaces',
      're-marshals to identical canonical bytes; the two surfaces'],
  ];
  for (const [input, expected] of cases) assert.equal(clean(input), expected, input);
});

test('a digit-bearing aside survives the empty-parenthetical rule', () => {
  // "(1–100)" has no letters. A rule that removed letter-free asides would eat it.
  assert.equal(
    clean(`Per-tenant ${decisionRef(63)} shed-priority override (1–100), a contention preference.`),
    'Per-tenant shed-priority override (1–100), a contention preference.',
  );
});

test('the article agrees with whatever the strip left behind', () => {
  assert.equal(clean(`not an ${decisionRef(42)} token`), 'not a token');
  assert.equal(clean(`a ${decisionRef(42)} identity claim`), 'an identity claim');
  assert.equal(clean(`An ${decisionRef(42)} token`), 'A token');
});

test('a citation broken across two comment lines is repaired, not mangled', () => {
  // An internal citation is split across two comment lines.
  const input = `The rule-authoring home is device-management (rules are PROFILE-homed, ${decisionRef(53)} §5 /\n`
    + `${decisionRef(45)}); event-processing owns the DETECT schema.`;
  assert.equal(
    clean(input),
    'The rule-authoring home is device-management (rules are PROFILE-homed);'
    + ' event-processing owns the DETECT schema.',
  );

  // Through the document path the strip takes the line break with it, so the block
  // is re-flowed back to the width it had rather than left as one long line.
  const doc = input.split('\n').map((l) => `# ${l}`).join('\n');
  for (const line of sanitizeSdl(doc).text.split('\n')) assert.ok(line.length <= 85, line);
});

test('"!" is not treated as sentence-ending punctuation', () => {
  // The corpus has "— null when\n# !ok. It decodes …". Pulling "!" up to the previous
  // line to tidy a stranded full stop would produce "null when!ok".
  const input = `The compiled JSON — null when (${decisionRef(23)})\n!ok. It decodes to the same rule.`;
  assert.match(clean(input), /null when\n!ok\./);
});

test('a line that was only a citation is dropped, not left as a bare hash', () => {
  const sdl = [
    '# together they filter the (anchorType, anchorToken) columns on event_anchors',
    `# (${decisionRef(44)}).`,
    'type Foo {',
  ].join('\n');
  const out = sanitizeSdl(sdl).text.split('\n');
  assert.equal(out.filter((l) => l.trim() === '#').length, 0, 'a bare "#" was left behind');
  assert.equal(out.at(-1), 'type Foo {');
  assert.match(out.slice(0, -1).join(' ').replace(/# /g, ''), /columns on event_anchors\.$/);
});

test('a block is rewrapped only when a strip made it wider than it started', () => {
  const narrow = ['# One tier offer: on the menu of every tenant at this tier', `# (${decisionRef(65)} decision 10).`];
  const out = sanitizeSdl(narrow.join('\n')).text.split('\n');
  assert.ok(out.every((l) => l.length <= 58), out.join('\n'));
});

// ---------------------------------------------------------------------------
// What the sanitizer must NOT touch. The collateral-damage half.
// ---------------------------------------------------------------------------

test('a document with no citation comes back byte-identical', () => {
  const sdl = [
    '# Copyright The DeviceChain Authors',
    '# SPDX-License-Identifier: Apache-2.0',
    '',
    '# Creates count devices numbered (startIndex .. startIndex+count-1) from the',
    '# templates. Geometry is {"coordinates":[[[lon,lat],...]]}.',
    '# Times are RFC3339; coordinates are WGS84 / EPSG:4326.',
    '# The operator has to make a decision here; read-only in this slice.',
    'type Query {',
    '    devices(criteria: DeviceSearchCriteria!): DeviceSearchResults!',
    '}',
  ].join('\n');
  assert.equal(sanitizeSdl(sdl).text, sdl);
});

test('non-comment lines are never rewritten', () => {
  const sdl = [`# A device (${decisionRef(12)}).`, 'type Device { adr: String! }'].join('\n');
  assert.equal(sanitizeSdl(sdl).text.split('\n')[1], 'type Device { adr: String! }');
});

test('"a slice of" is prose, not a roadmap coordinate', () => {
  assert.equal(hasCitation('applies to a slice of the fleet'), false);
  assert.equal(clean(`applies to a slice of the fleet (${decisionRef(61)}).`), 'applies to a slice of the fleet.');
});

// ---------------------------------------------------------------------------
// The gate. Every rule shown to fire, and shown not to fire on lookalikes.
// ---------------------------------------------------------------------------

test('the gate reports every form of dead citation it claims to', () => {
  const decisionLog = ['.agent-os', 'product', 'decisions.md'].join('/');
  const planted = [
    `# See ${decisionRef(12)} for the rationale.`,
    `# See the ${DECISION_PREFIX} for the rationale.`,
    '# The canonical form is defined in §3.2.',
    '# Landed in slice 9e.',
    '# Landed in slice C4b.',
    '# Landed in slice b.',
    '# Refined by SD-3.',
    '# See decision 7 for the cascade.',
    `# Recorded under ${decisionLog}.`,
  ];
  for (const line of planted) {
    const found = scan('planted.graphql', line, new Set([1]));
    assert.ok(found.length > 0, `gate did not fire on: ${line}`);
  }
});

test('the gate reports the wreckage a bad strip leaves behind', () => {
  const planted = [
    '# A uniform reference to an entity ().',
    '# A bundle of authorities (, RBAC).',
    '# A bundle of authorities (RBAC /).',
    '# A persisted command to a device .',
    '# The instance admin API —.',
    '# An operator-defined tier,.',
  ];
  for (const line of planted) {
    const found = scan('planted.graphql', line, new Set([1]));
    assert.ok(found.length > 0, `gate did not fire on: ${line}`);
  }
});

test('the gate leaves public standards and ordinary English alone', () => {
  const fine = [
    '# Times are RFC3339 strings.',
    '# Coordinates are WGS84 / EPSG:4326 decimal degrees.',
    '# The operator has to make a decision — displayOrder is not a rank.',
    '# Read-only in this slice.',
    '# A device credential rotates on demand.',
  ];
  for (const line of fine) {
    assert.deepEqual(scan('fine.graphql', line, new Set([1])), [], line);
  }
});

test('the mangle rules do not fire on punctuation the sanitizer never wrote', () => {
  // Both of these are correct as authored and both trip a mangle rule. Scoping the
  // rules to rewritten lines is the only thing keeping them quiet.
  const untouched = [
    '# Geometry is {"coordinates":[[[lon,lat],...]]}.',
    '# Creates devices numbered (startIndex .. startIndex+count-1).',
  ];
  for (const line of untouched) {
    assert.deepEqual(scan('untouched.graphql', line), [], line);
    assert.ok(scan('touched.graphql', line, new Set([1])).length > 0,
      'the rule this is guarding against should still exist');
  }
});

test('NEGATIVE CONTROL: the gate is not vacuous against the real corpus', () => {
  // A gate over generated output goes quiet when the generator changes shape, and a
  // clean run then proves nothing. Run the same gate over the UNSANITIZED sources:
  // it has to light up, or every green run above is meaningless.
  let raw = 0;
  for (const s of SCHEMAS) {
    const text = readFileSync(join(REPO, s.source), 'utf8');
    const all = new Set(text.split('\n').map((_l, i) => i + 1));
    raw += scan(s.source, text, all).length;
  }
  assert.ok(raw > 100, `gate found only ${raw} problems in the raw corpus; expected the ~163 citations`);
});

// ---------------------------------------------------------------------------
// The floors under discovery. Each shown to fire.
// ---------------------------------------------------------------------------

test('the real tree reconciles against the manifest, both directions', () => {
  reconcile(discover());
});

test('a schema in the tree with no manifest entry fails the build', () => {
  assert.throws(
    () => reconcile([...discover(), 'backend/services/brand-new/graphql/schema.graphql']),
    (e) => e instanceof GenerateError && /no manifest entry/.test(e.headline),
  );
});

test('a renamed directory fails the build — the direction a glob cannot see', () => {
  // Rename backend/services/device-state/graphql/ and the glob simply returns one
  // fewer file. Nothing in the forward direction notices. This is what does.
  const renamed = discover().filter((s) => !s.startsWith('backend/services/device-state/'));
  assert.throws(
    () => reconcile(renamed),
    (e) => e instanceof GenerateError && /does not exist/.test(e.headline),
  );
});

test('an unrecognized schema filename fails rather than guessing an auth plane', () => {
  assert.throws(
    () => resolve({ source: 'backend/services/x/graphql/internal_schema.graphql', area: 'x' }),
    (e) => e instanceof GenerateError && /unrecognized schema filename/.test(e.headline),
  );
});

// 🔴 THE EXTENSION FLOOR, AND ITS NEGATIVE CONTROL. Discovery is a directory read,
// and a directory read that quietly skips a file is indistinguishable from a
// directory that does not contain it. Three schemas lived under a different
// extension for a long time and were dropped in exactly that silence — by a
// *.graphql glob here, and by addlicense in the SPDX header job, which has no
// handler for the extension and reports nothing about a file it cannot parse.
//
// The control is the tree itself: discovery over the real repository must find every
// schema and throw nothing, or the refusal below would be firing on the wrong thing.
test('discovery refuses a schema artifact under an unsupported extension', () => {
  const tree = mkdtempSync(join(tmpdir(), 'dc-schema-ext-'));
  const dir = join(tree, 'backend', 'services', 'device-state', 'graphql');
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, 'schema.graphql'), 'type Query { a: String }\n');

  // Control: the accepted extension alone discovers cleanly.
  assert.deepEqual(discover(tree), ['backend/services/device-state/graphql/schema.graphql']);

  for (const ext of REFUSED_SCHEMA_EXTENSIONS) {
    const stray = join(dir, `settings_schema${ext}`);
    writeFileSync(stray, 'type Query { b: String }\n');
    assert.throws(
      () => discover(tree),
      (e) => e instanceof GenerateError
        && e.headline.includes(`settings_schema${ext}`)
        && /unsupported extension/.test(e.headline),
      `a ${ext} schema was discovered without complaint`,
    );
    rmSync(stray);
  }

  // And back to clean, so the refusal is shown to be about the file rather than
  // about the fixture having been permanently poisoned.
  assert.deepEqual(discover(tree), ['backend/services/device-state/graphql/schema.graphql']);
  rmSync(tree, { recursive: true, force: true });
});

test('every schema in the real tree carries the one supported extension', () => {
  const found = discover();
  assert.ok(found.length >= 14, `discovered only ${found.length} schema(s)`);
  for (const s of found) assert.ok(s.endsWith(SCHEMA_EXTENSION), s);
});

// ---------------------------------------------------------------------------
// The published set.
// ---------------------------------------------------------------------------

test('the required outputs are published, asserted by name', () => {
  const names = new Set(buildArtifacts().map((a) => a.name));
  // Not a count: these are the three a *.graphql glob once dropped, and 11 files
  // looks as complete as 14 does. The one it dropped silently was login.
  for (const required of REQUIRED_OUTPUTS) assert.ok(names.has(required), `missing ${required}`);
});

test('the required-output check can actually fail', () => {
  // Not by removing a schema — the manifest floor fires on that first, in both
  // directions, so that scenario says nothing about whether THIS check works.
  //
  // The reachable failure is a change to the naming scheme. Relabel the area and
  // every source still reconciles perfectly, while the published URL moves out from
  // under every link to it. That is the one the floor is blind to.
  const relabelled = SCHEMAS.map((s) => (
    s.area === 'user-management' ? { ...s, area: 'users' } : s));

  reconcile(discover(), relabelled); // the floor is satisfied: no source path moved
  assert.throws(
    () => buildArtifacts(REPO, relabelled),
    (e) => e instanceof GenerateError && /required output/.test(e.headline),
    'the required-output check cannot fire, which makes it decoration',
  );
});

test('the placeholder area is explained in the index rather than served as a schema', () => {
  const artifacts = buildArtifacts();
  assert.equal(artifacts.find((a) => a.name === 'event-sources.graphql'), undefined);

  const index = JSON.parse(artifacts.find((a) => a.name === 'index.json').text);
  const row = index.areas.find((a) => a.area === 'event-sources');
  assert.equal(row.api, false);
  assert.match(row.note, /no GraphQL API of its own/);
});

test('the index gives every published schema a plane, a token and an endpoint', () => {
  const artifacts = buildArtifacts();
  const index = JSON.parse(artifacts.find((a) => a.name === 'index.json').text);

  for (const area of index.areas) {
    if (area.api === false) continue;
    assert.ok(index.planes[area.plane], `${area.area}: unknown plane ${area.plane}`);
    assert.ok(area.token, `${area.area}: no token named`);
    assert.match(area.endpoint, /^\/api\/[a-z-]+\/(graphql|admin\/graphql|settings\/graphql)$/);
    assert.ok(artifacts.some((a) => `${SITE}/schema/${a.name}` === area.schema), `${area.area}: ${area.schema} not published`);
  }
  // Every published artifact is reachable from the index — no orphan files.
  const listed = new Set([
    ...index.areas.filter((a) => a.schema).map((a) => a.schema),
    ...index.deviceProtocol.schemas.map((d) => d.schema),
  ]);
  for (const a of artifacts) {
    if (a.name === 'index.json') continue;
    assert.ok(listed.has(`${SITE}/schema/${a.name}`), `${a.name} is served but absent from the index`);
  }
});

test('the two admin planes and the settings plane keep their mounts', () => {
  const index = JSON.parse(buildArtifacts().find((a) => a.name === 'index.json').text);
  const at = (name) => index.areas.find((a) => a.schema === `${SITE}/schema/${name}`);

  assert.equal(at('user-management-admin.graphql').endpoint, '/api/user-management/admin/graphql');
  assert.equal(at('user-management-settings.graphql').endpoint, '/api/user-management/settings/graphql');
  assert.equal(at('ai-inference-admin.graphql').endpoint, '/api/ai-inference/admin/graphql');
  assert.equal(at('user-management-admin.graphql').plane, 'identity');
  assert.equal(at('device-management.graphql').plane, 'tenant');
  assert.equal(at('ai-inference.graphql').plane, 'service');
});

test('every internal link in llms.txt resolves', () => {
  // llms.txt is a static asset, so Docusaurus's onBrokenLinks never sees it: it can
  // rot silently into a file whose whole job is telling a machine where to look.
  // The first draft of it linked /reference/domain-model, which is /concepts/.
  const text = readFileSync(join(REPO, 'docs', 'static', 'llms.txt'), 'utf8');
  const links = [...text.matchAll(/\]\((\/[^)]*)\)/g)].map((m) => m[1]);
  assert.ok(links.length >= 5, `only found ${links.length} internal links to check`);

  const published = new Set(buildArtifacts().map((a) => `/schema/${a.name}`));
  for (const link of links) {
    if (link.startsWith('/schema/')) {
      assert.ok(published.has(link), `llms.txt links ${link}, which is not published`);
    } else if (link === '/sitemap.xml') {
      // Emitted by the sitemap plugin at build time; nothing to check in the tree.
    } else {
      const page = join(REPO, 'docs', 'docs', `${link.replace(/^\//, '')}.md`);
      assert.ok(existsSync(page), `llms.txt links ${link}, but ${page} does not exist`);
    }
  }
});

test('every published schema opens with a banner routing back to the index', () => {
  // Arriving at one file is the common case. Without this the reader has the types
  // and no way to learn the endpoint, the token, or that twelve siblings exist.
  for (const a of buildArtifacts()) {
    if (!a.name.endsWith('.graphql')) continue; // the index, and the device contract (JSON)
    const head = a.text.split('\n').slice(0, 16).join('\n');
    assert.match(head, /DeviceChain GraphQL schema: /, a.name);
    assert.match(head, /^#\s+Endpoint\s+https:\/\/<your-host>\/api\//m, a.name);
    assert.match(head, /^#\s+Authorize\s+\S/m, a.name);
    assert.match(head, /^#\s+All areas\s+https?:\/\/\S+\/schema\/index\.json$/m, a.name);
    // The licence header stays first.
    assert.match(a.text, /^# Copyright The DeviceChain Authors\n# SPDX-License-Identifier/, a.name);
  }
});

test('the canonical host matches the one the site is configured to serve from', () => {
  // CANONICAL is a copy of docusaurus.config.ts's `url`, because that file is
  // TypeScript and this script runs before anything could transpile it. A copy that
  // nothing compares is a copy that drifts.
  const config = readFileSync(join(REPO, 'docs', 'docusaurus.config.ts'), 'utf8');
  const url = /^\s*url:\s*'([^']+)'/m.exec(config);
  assert.ok(url, 'could not find `url:` in docusaurus.config.ts');
  assert.equal(CANONICAL, url[1]);
});

// SITE is resolved once at module load, so each case re-imports with a distinct
// query string to get a fresh instance. The await has to be INSIDE the try: a
// `finally` restoring process.env around a returned promise runs before the module
// body ever reads it, and the assertion then measures the default. That mistake
// passes the production case for the wrong reason, since the default IS canonical.
async function siteUnder(env, tag) {
  const saved = { ...process.env };
  try {
    Object.assign(process.env, env);
    const mod = await import(`./generate-schema.mjs?${tag}`);
    return mod.SITE;
  } finally {
    process.env = saved;
  }
}

test('a production build advertises the canonical host, not a hosting subdomain', async () => {
  // The regression this exists for: DEPLOY_PRIME_URL is NOT the site URL on a
  // production deploy. Netlify set it to https://main--devicechain-docs.netlify.app,
  // and every published schema went out advertising that instead of the domain
  // people actually link to. Everything returned 200, so only the body showed it.
  const site = await siteUnder({
    CONTEXT: 'production',
    DEPLOY_PRIME_URL: 'https://main--devicechain-docs.netlify.app',
  }, 'production');
  assert.equal(site, CANONICAL);
  assert.ok(!site.includes('netlify.app'));
});

test('a deploy preview advertises itself, so a review reads its own artifacts', async () => {
  const site = await siteUnder({
    CONTEXT: 'deploy-preview',
    DEPLOY_PRIME_URL: 'https://deploy-preview-999--devicechain-docs.netlify.app',
  }, 'preview');
  assert.equal(site, 'https://deploy-preview-999--devicechain-docs.netlify.app');
});

test('the index carries absolute URLs, because it gets fetched and passed on', () => {
  const index = JSON.parse(buildArtifacts().find((a) => a.name === 'index.json').text);
  assert.match(index.baseUrl, /^https?:\/\//);
  for (const area of index.areas) {
    if (area.api === false) continue;
    assert.match(area.schema, /^https?:\/\/\S+\/schema\/\S+\.graphql$/, area.area);
  }
});

test('the published SDL still parses as the schema it came from', () => {
  // The pipeline only writes comments — the sanitizer edits them, the banner adds
  // some — so every type, field and directive must survive byte-for-byte. Comparing
  // the lines that are neither comment nor blank says exactly that, without pulling
  // a GraphQL parser into the docs build. Blank lines are excluded deliberately:
  // they are not schema, and the banner adds one.
  const strip = (t) => t.split('\n').filter((l) => l.trim() !== '' && !/^[ \t]*#/.test(l)).join('\n');
  for (const artifact of buildArtifacts()) {
    if (!artifact.name.endsWith('.graphql')) continue;
    const entry = SCHEMAS.find((s) => s.source.endsWith(`/${artifact.name.replace(/\.graphql$/, '')}`)
      || artifact.name === `${s.area}.graphql` && /\/schema\.graphql$/.test(s.source)
      || artifact.name === `${s.area}-admin.graphql` && /admin_schema\./.test(s.source)
      || artifact.name === `${s.area}-settings.graphql` && /settings_schema\./.test(s.source));
    assert.ok(entry, `no source for ${artifact.name}`);
    assert.equal(strip(artifact.text), strip(readFileSync(join(REPO, entry.source), 'utf8')), artifact.name);
  }
});

// ---------------------------------------------------------------------------
// The device protocol contract: JSON Schemas published verbatim under /schema/device/.
// ---------------------------------------------------------------------------

test('the device contract is published by name, verbatim, under device/', () => {
  const artifacts = buildArtifacts();
  // By name, not by count: these are the URLs the device-protocol page links to.
  for (const name of [
    'device-event', 'measurement-payload', 'location-payload', 'alert-payload',
    'new-relationship-payload', 'command-delivery', 'command-response',
    'command-pull', 'command-pull-response',
  ]) {
    const published = artifacts.find((a) => a.name === `device/${name}.schema.json`);
    assert.ok(published, `device/${name}.schema.json is not published`);
    const entry = DEVICE_SCHEMAS.find((s) => s.source.endsWith(`/${name}.schema.json`));
    assert.equal(published.text, readFileSync(join(REPO, entry.source), 'utf8'), name);
  }
  const index = JSON.parse(artifacts.find((a) => a.name === 'index.json').text);
  assert.equal(index.deviceProtocol.schemas.length, DEVICE_SCHEMAS.length);
  for (const d of index.deviceProtocol.schemas) {
    // Prefix compared as a string, not interpolated into a RegExp, so no escaping is needed.
    assert.ok(d.schema.startsWith(`${SITE}/schema/device/`), `${d.schema}: not under ${SITE}`);
    assert.match(d.schema.slice(SITE.length), /^\/schema\/device\/[a-z-]+\.schema\.json$/);
    assert.ok(d.title && d.role, `${d.schema}: no title or role`);
  }
});

test('the real tree reconciles against the device manifest, both directions', () => {
  reconcileDevice(discoverDevice(), DEVICE_SCHEMAS);
});

test('a device contract file with no manifest entry fails the build', () => {
  assert.throws(
    () => reconcileDevice([...discoverDevice(), 'backend/services/x/contract/new.schema.json'], DEVICE_SCHEMAS),
    (e) => e instanceof GenerateError && /no manifest entry/.test(e.headline),
  );
});

test('a device contract file that disappears from the tree fails the build', () => {
  // The direction a glob cannot see: discovery simply stops finding the file.
  const discovered = discoverDevice().filter((f) => !f.endsWith('/device-event.schema.json'));
  assert.throws(
    () => reconcileDevice(discovered, DEVICE_SCHEMAS),
    (e) => e instanceof GenerateError && /does not exist/.test(e.headline),
  );
});

// A throwaway tree holding one contract file, for the checks that read its content.
function contractTree(doc) {
  const repo = mkdtempSync(join(tmpdir(), 'devcontract-'));
  mkdirSync(join(repo, 'backend', 'services', 'x', 'contract'), { recursive: true });
  writeFileSync(join(repo, 'backend', 'services', 'x', 'contract', 'a.schema.json'), JSON.stringify(doc));
  return { repo, manifest: [{ source: 'backend/services/x/contract/a.schema.json', role: 'test' }] };
}

test('a device contract whose $id is not its published URL fails the build', () => {
  const { repo, manifest } = contractTree({
    $schema: 'https://json-schema.org/draft/2020-12/schema',
    $id: 'https://example.com/a.schema.json',
    type: 'object',
  });
  try {
    assert.throws(
      () => buildDeviceArtifacts(repo, manifest),
      (e) => e instanceof GenerateError && /not the URL it is published at/.test(e.headline),
    );
    // NEGATIVE CONTROL: the same file with the right $id is accepted, so the refusal
    // above is about the $id and not about the throwaway tree.
    const { repo: ok, manifest: m } = contractTree({
      $schema: 'https://json-schema.org/draft/2020-12/schema',
      $id: `${CANONICAL}/schema/device/a.schema.json`,
      type: 'object',
    });
    try {
      assert.equal(buildDeviceArtifacts(ok, m)[0].name, 'device/a.schema.json');
    } finally {
      rmSync(ok, { recursive: true, force: true });
    }
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});

test('a device contract that $refs an unpublished file fails the build', () => {
  const { repo, manifest } = contractTree({
    $schema: 'https://json-schema.org/draft/2020-12/schema',
    $id: `${CANONICAL}/schema/device/a.schema.json`,
    type: 'object',
    properties: { p: { $ref: 'missing.schema.json' } },
  });
  try {
    assert.throws(
      () => buildDeviceArtifacts(repo, manifest),
      (e) => e instanceof GenerateError && /not published/.test(e.headline),
    );
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});

test('the device contract is served as JSON, in every locale', () => {
  // /schema/* serves text/plain (right for SDL), and Netlify applies every matching
  // rule, so the device rules must come AFTER it to win Content-Type — the same
  // ordering index.json relies on. Both the root and the /:locale/ copy, because a
  // prefix rule does not reach the localized one.
  const headers = readFileSync(join(REPO, 'docs', 'static', '_headers'), 'utf8');
  for (const [wild, device] of [['/schema/*', '/schema/device/*'], ['/:locale/schema/*', '/:locale/schema/device/*']]) {
    const w = headers.indexOf(`\n${wild}\n`);
    const d = headers.indexOf(`\n${device}\n`);
    assert.ok(w !== -1 && d !== -1, `${device} has no rule`);
    assert.ok(d > w, `${device} must be listed after ${wild}`);
    const block = headers.slice(d + 1).split('\n\n')[0];
    assert.match(block, /Content-Type: application\/json; charset=utf-8/, device);
    assert.match(block, /Access-Control-Allow-Origin: \*/, device);
  }
});
