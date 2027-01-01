# Contributing to DeviceChain

Thanks for your interest in improving DeviceChain! This guide covers how to get help, the legal
prerequisites for contributing, the local checks your change must pass, and what we expect in a
pull request. The [roadmap](ROADMAP.md) lists what the project intends to work on; if you are looking
for something to build, start there or with the open [issues](https://github.com/devicechain-io/devicechain/issues).

## Getting help

You do not need to contribute code to be useful to this project — telling us what broke
is a contribution.

| What you have | Where it goes |
| --- | --- |
| A question, or something that confused you | [Discussions](https://github.com/devicechain-io/devicechain/discussions) |
| An idea or feature request | [Discussions → Ideas](https://github.com/devicechain-io/devicechain/discussions/categories/ideas) (the [roadmap](ROADMAP.md) shows what is already planned) |
| Something is broken | [Open an issue](https://github.com/devicechain-io/devicechain/issues/new/choose) |
| A security vulnerability | Email **admin@devicechain.io** — see [below](#reporting-security-issues) |

We would rather hear a rough report now than a polished one
after the problem has cost you a week. "I got stuck at step three and gave up" is a perfectly
good issue.

## Contributor License Agreement (required)

In two lines: you sign a CLA once, by commenting on your first pull request, and it lets the project
distribute and relicense your contribution while **you keep the copyright to it**. A bot blocks the
merge until every commit author on the PR has signed.

DeviceChain is stewarded by **IoT Innovations, LLC**. The CLA grants the steward a broad license to
your contribution, including the right to sublicense. That lets the project relicense or dual-license
in the future if needed, without tracking down every contributor.

- **Individuals:** read [ICLA.md](ICLA.md).
- **Companies** (or anyone contributing as part of their employment): have an authorized
  representative complete [CCLA.md](CCLA.md) and email it to **admin@devicechain.io**. Your
  account must be listed in its Schedule B.

**How to sign:** when you open your first pull request, the CLA Assistant workflow
([`.github/workflows/cla.yml`](.github/workflows/cla.yml)) comments with a link to the ICLA. To
sign, reply on the PR with exactly this comment:

```text
I have read the CLA Document and I hereby sign the CLA
```

The signature is recorded in the repository's `cla-signatures` branch, and the check turns green.
Comment `recheck` if it does not update. Bot accounts such as Dependabot are exempt.

> Why a CLA and not just a DCO sign-off? A [Developer Certificate of
> Origin](https://developercertificate.org/) only certifies provenance; it does not
> grant the license rights the project needs to keep relicensing options open. We
> therefore use a CLA.

## Licensing intent

DeviceChain is released under the [Apache License 2.0](LICENSE), and the project intends to
keep publishing it under Apache-2.0. The CLA exists so that the project holds clear rights to
what it distributes; among other things, it lets the steward, IoT Innovations, LLC, offer the
code under other terms as well as Apache-2.0. This statement is an expression of intent, not a
contract. It does not change the CLA or the license, and the CLA and the license are what
govern your contribution.

## Ground rules

There is no separate code of conduct document yet, so these are the rules we hold ourselves to:

- Be respectful and constructive. Assume good intent. Harassment and personal attacks are not
  acceptable in issues, pull requests or Discussions; to report one, email **admin@devicechain.io**.
- Discuss non-trivial changes in an issue before opening a large PR.
- One logical change per PR; keep diffs focused and reviewable.

## License headers

Every new source file **must** begin with the two-line SPDX header:

```go
// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
```

Copyright is attributed to **"The DeviceChain Authors"** — do **not** add a year or
attribute to any individual or company. For files with `//go:build` constraints, the
header goes above the build tag, separated by a blank line. Add or verify headers in
bulk:

```bash
# add header to any missing files
go run github.com/google/addlicense@latest -f hack/license-header.txt backend
# verify (CI enforces this)
go run github.com/google/addlicense@latest -check -f hack/license-header.txt backend
```

"DeviceChain" is a trademark of IoT Innovations, LLC — see [TRADEMARK.md](TRADEMARK.md)
before using the name or logo beyond ordinary referential use.

## Local checks (these are the CI gates)

In short: Go modules are built and tested one at a time (`go test ./...` inside the module you
changed), the frontend needs `npm ci`, `npm run codegen`, `npm run typecheck`, `npm test` and
`npm run build`, and the docs need `npm ci && npm run build` in `docs/`. The details, and the
traps in each, follow. For running a single service against local dependencies, see
[Local Development](docs/docs/guides/local-development.md).

**Run the Go checks with a module as the working directory, not the repo root.** The
root is not a Go module, so `go build ./...` there fails outright with `directory prefix
. does not contain modules listed in go.work`, and `gofmt -l .` reports files under
`_legacy/` — an archived tree that is deliberately not maintained. CI runs each module
separately, and so should you:

```bash
cd backend/core     # ...or whichever module you touched
gofmt -l .          # must print nothing
GOWORK=off go mod tidy -diff   # must print nothing
go build ./...
go vet ./...
go test ./...
```

`backend/cli` and `backend/k8s` also need a local Kubernetes API server for their
tests: some of them start a real `kube-apiserver` and `etcd` as local processes (no
cluster involved), and they fail, rather than skip, when the binaries are missing.
Install them once and export the variable in the shell you run the tests or the sweep
from. From the repository root:

```bash
cd backend/k8s && make envtest
export KUBEBUILDER_ASSETS="$(bin/setup-envtest use "$(sed -n 's/^ENVTEST_K8S_VERSION[[:space:]]*=[[:space:]]*//p' Makefile)" -p path)"
cd -
```

The version is the one `backend/k8s/Makefile` pins, which CI uses for both modules.
`setup-envtest` prints an absolute path, so the variable holds in every module.

On Windows, the `backend/cli` tests that start an API server are not built: the test library that
starts it does not compile there at the version this repository pins. The rest of that package's
tests still compile. The tests in `backend/k8s/controllers` do not build on Windows.

To sweep every module before pushing, **save this to a file and run it** — it ends in
`exit`, so pasting it into your shell will close it. The workspace enumerates its own
modules, so the script never falls out of step with `go.work`:

```bash
rc=0
for m in $(go list -m -f '{{.Dir}}'); do
  ( cd "$m" || exit 1
    fmt="$(gofmt -l .)"; [ -z "$fmt" ] || { echo "not gofmt-clean:"; echo "$fmt"; exit 1; }
    go build ./... && go vet ./... && go test ./...
  ) || { echo "FAILED: $m"; rc=1; }
done
"$(git rev-parse --show-toplevel)/hack/check-go-mod-tidy.sh" || rc=1
exit "$rc"
```

Two details in that script are load-bearing: `gofmt -l` exits 0 even when it names
files, so its *output* is tested rather than its status; and the loop records `rc=1`
rather than just printing, because `... || echo "FAILED: $m"` would make the loop's exit
status that of the `echo` — always 0 — so every module could fail and the sweep would
still look green.

The last line checks that each module's `go.mod` and `go.sum` are what `go mod tidy`
would leave them as with the module resolved on its own; builds in the workspace cannot
see that difference. When it names a module, run the command it prints.

Area-specific checks when you touch them:

```bash
# dcctl
cd backend/cli && make build

# frontend
cd frontend && npm ci && npm run codegen && npm run typecheck && npm test && npm run build

# helm — a bare `helm template` fails: every profile needs an instance root key (the
# JWT signing key is sealed under it), so pass a throwaway one. (dcctl bootstrap mints the real one.)
helm lint deploy/helm/devicechain
helm template deploy/helm/devicechain \
  --set "instance.config.infrastructure.secrets.rootKey=$(openssl rand -base64 32)" >/dev/null

# opentofu
# fmt covers the whole tree; init and validate act on ONE directory each, so they
# run per root. -upgrade because the providers are pinned exactly and a lock file
# left by an earlier init keeps the old versions, which a plain init refuses.
# hack/tofu-roots.sh is the same discovery CI uses, and it fails rather than
# returning an empty list -- so this cannot quietly validate nothing.
(cd deploy/opentofu && tofu fmt -check -recursive)
for root in $(hack/tofu-roots.sh); do
  ( cd "$root" && tofu init -upgrade -backend=false && tofu validate ) || break
done
```

See [CLAUDE.md](CLAUDE.md) for the fuller repository guide (repository layout and
conventions).

## Changing the database schema

Four rules, and CI enforces three of them. They exist because DeviceChain services roll
one pod at a time against a database that is not versioned with them.

**1. Append a migration; never edit one that exists.** That includes the frozen baseline
each area starts from. A migration is a snapshot of a moment, not a description of the
current schema. Editing one silently changes what a *fresh* install builds while every
existing database applies cleanly and looks healthy — so the failure appears on someone
else's machine, weeks later, as `column already exists`.

There is one maintainer exception, mentioned so this page and the maintainer guide do not
disagree rather than because you should reach for it: a change that alters a migration's
**re-runnability alone**, and can prove with the schema gates that what a fresh install
builds does not move, is not the thing this rule exists to prevent. It has been used once.
If you are contributing, append.

**2. A migration declares its own structs.** Never point a migration at a live model.
The model is the current incarnation of the type; the migration is what the schema looked
like the day it was written. Wire the two together and every future model change quietly
rewrites history. Seeds count: insert through the snapshot type, with literal values.

**3. A migration must be individually re-runnable.** Migrations run outside a transaction
— TimescaleDB forbids DDL inside one — so a migration that fails partway is *not* rolled
back, and it replays from the top on the next boot. If the second run fails, the service
crash-loops on a half-built schema with no way forward.

In practice: `IF NOT EXISTS` on every `CREATE` and `ADD COLUMN`, `ON CONFLICT` on every
seed, and **name your indexes** — an unnamed `CREATE INDEX` does not fail on a replay, it
quietly creates a second index under a derived name, written on every insert and read by
nothing. `hack/migration-diff.sh replay` checks all of this, in CI, on every PR.

**4. Old and new schema must be readable by both old and new pods.** During a rolling
update the two run side by side against one database, so a change that only the new code
can read takes the old pods down while they are still serving. Expand first, contract
later: add the new column, ship code that writes both and reads either, and only remove
the old one in a *later* release once nothing reads it. A rename is a drop plus an add,
so it needs the same two steps.

The schema gates need Docker and take a few minutes, so they are not in the per-module
loop above:

```bash
hack/migration-diff.sh verify     # schemas still match their goldens; also runs the
                                  # replay and tenant-coverage gates and the purge drill
hack/migration-diff.sh snapshot   # refresh the goldens after an intended schema change
```

## Changing a GraphQL schema

Every served schema (`backend/services/*/graphql/*.graphql`) is compared with the same
schema at the last release, and a change that would break a client written against that
release fails CI. Breaking means removing or renaming a type, field, argument, input field,
enum value or union member; changing a type (except making an output field non-null or an
input optional); and adding a required argument or input field, or removing the default
that let a client omit a non-null one. New enum values, union members and changed defaults
are reported but do not fail. Any other addition is fine.

```bash
hack/check-graphql-compat.sh          # against the nearest release tag; needs the tags fetched
```

**Prefer the additive change.** Add the new field or argument next to the old one and mark
the old one deprecated, with a reason that names its replacement:

```graphql
devices(tokens: [String!]): [Device!]! @deprecated(reason: "Use devicesPage(tokens:), which pages.")
```

A bare `@deprecated` fails the check: it is served as "No longer supported", which tells a
client it must move without telling it where.

**If the break is intended**, declare it. The failure prints the exact line to add to
[`backend/tools/docsgql/sdlcompat/breaks.txt`](backend/tools/docsgql/sdlcompat/breaks.txt);
replace the placeholder with the reason and what a client uses instead:

```text
v0.24.0 device-management Query.devices field-removed Replaced by devicesPage, which pages.
```

A declaration applies only against the release it names, so it expires by itself when the
next release is tagged (the check then reports it for deletion). Before v1.0.0 a declared
break can ship in any release, and that release's highlights must say it breaks. From v1.0.0
a break in a covered interface ships only in a major release; see the
[versioning policy](docs/docs/deployment/versioning-policy.md).

**The frontend must also work against the last release.** Upgrades roll: old and new pods run
side by side, and the frontend rolls on its own schedule, so the console of a new release can send
its operations to a service pod of the last one. A service refuses a document that selects a field
or passes an argument it does not define, and a variable carrying an input field or an enum value it
does not define, so an operation that uses something this release added fails until the rollout
finishes. `backend/core/graphql/client_documents_previous_release_test.go` validates every document
the frontend sends (the console's generated documents, the dashboard viewer's and the npm
packages') against the last release's served schemas, checked in under
`backend/core/graphql/testdata/previous-release`. If your operation fails there, probe for the new
shape and fall back (the console's pattern is `frontend/apps/console/src/lib/api/rolling-upgrade.ts`:
try, recognise the refusal, retry without what is new), test the fallback, and add the operation to
`previousReleaseExemptions` naming the file and the symbol that does it. The test checks that the
file exists, is not a test, contains the symbol and names the operation, and fails an entry that is
no longer needed.

## Changing dcctl, the device contract or the device topics

The compatibility checks below compare the working tree with a release baseline. For
surfaces with a declarations file, record an intended break in the same format as GraphQL
(`<baseline-tag> <surface> <coordinate> <kind> <reason>`), and the failure prints the exact
line to add. Declarations expire when the next release is tagged, a declaration that matches
no change fails, and a break always ships with a `"breaking": true` line in the release
highlights.

| Surface | Run | Breaking | Declare in |
| --- | --- | --- | --- |
| **dcctl** commands and flags | `hack/check-cli-compat.sh` | a removed command, alias or flag; a changed flag type; a changed or dropped shorthand; a flag that becomes required or joins a flag group. A changed default or usage line, or a newly hidden or deprecated command or flag, is reported and does not fail | [`apicompat/clitree/breaks.txt`](backend/tools/docsgql/apicompat/clitree/breaks.txt) |
| **Device wire contract** (`backend/services/*/contract/*.schema.json`) | `hack/check-schema-compat.sh contract` | a removed property or file; a property that becomes required; a narrowed type or enum; an object that stops accepting unlisted properties; a tightened bound (`multipleOf` and `uniqueItems` included); a new or changed pattern or format. Inside `allOf`/`anyOf`/`oneOf` and `then`/`else` the same rules apply where the entries can be paired; what the check cannot decide fails until declared: a changed `if` or `not`, entries it cannot pair, an external `$ref` that points elsewhere, any validation keyword it does not model. A new enum value or a relaxed requirement is reported | [`apicompat/jsonschema/breaks.txt`](backend/tools/docsgql/apicompat/jsonschema/breaks.txt) |
| **Device topic layout** | `hack/check-schema-compat.sh topics` | a topic a device could publish or subscribe to that it no longer can (a renamed topic is one removal and one addition) | [`apicompat/topics/breaks.txt`](backend/tools/docsgql/apicompat/topics/breaks.txt) |
| **Instance v1 CRD** | `hack/check-schema-compat.sh instance-v1` | removals, renames, type changes, newly required fields, narrowed enums, tightened validation, and changes to the CRD identity, printer columns, subresources or existing condition and metadata vocabulary. Optional field additions pass | — |
| **Helm values** and **other CRD versions** | `hack/check-schema-compat.sh reports` | changes are printed for the release highlights | — |

Instance v1 starts from a checked-in snapshot derived from `v1.17.0`. The guard
verifies the snapshot against the stable tag it records and checks additions from the
selected v2 or later predecessor directly. Optional additions pass without a snapshot
update. After an intended addition ships, refresh the snapshot from its stable release
with `hack/check-schema-compat.sh --refresh-instance-v1 vX.Y.Z` and include the
updated snapshot. Run `hack/check-schema-compat.sh --self-test instance-v1` to
exercise the planted controls.

```text
v0.24.0 dcctl install:--dev flag-removed Replaced by --profile=dev, which also sets the placement.
v0.24.0 measurement-payload.schema.json $.entries[].unit property-removed Units now travel in the metric name.
v0.24.0 topics publish:{instance}/{tenant}/devices/{device}/events topic-removed Events move to .../telemetry.
```

A dcctl coordinate is the command path with dots (`install.bootstrap`, the root is `dcctl`),
`:--flag` for a flag and `@name` for an alias. A contract coordinate is the path to the
element, where `$` is the document, `$.a` a property, `$.a[]` an array's items and
`$.a{minItems}` a bound, and `$(allOf[0])` / `$(then)` a composition entry. A topic coordinate is `publish:` or `subscribe:` and the topic, with
`{instance}`, `{tenant}` and `{device}` as placeholders. The command tree and the topics are
read by building the release's own code, so neither has a file to keep in step by hand.

The device **credential types** (`ACCESS_TOKEN`, `MQTT_BASIC`, `X509_CERTIFICATE`) are frozen by
`TestCredentialVocabularyKeepsEveryShippedType` in `backend/services/device-management/model`: adding a
type means adding a row to `shippedCredentialTypes` in the same change, and removing one or changing how
it is presented fails the test, since a provisioned device would stop connecting.

## Changing the C# SDK or the npm packages

| Surface | Run | Breaking | Declare in |
| --- | --- | --- | --- |
| **C# SDK** (`DeviceChain.Sdk`) | `hack/check-csharp-api.sh` | a public symbol the last release shipped that is gone or changed. The build fails on any public symbol not listed in `PublicAPI.Shipped.txt` (the last release, frozen) or `PublicAPI.Unshipped.txt` (this cycle) | a `*REMOVED*` line in [`PublicAPI.Unshipped.txt`](sdks/csharp/src/DeviceChain.Sdk/PublicAPI.Unshipped.txt) |
| **npm packages** (`client`, `brand`, `dashboards`, `widgets`, `widget-sdk`) | `hack/check-npm-api.sh` | an export, a `package.json` `exports` subpath, or a line of a declaration (a member, an overload, a signature) the last release had. A member added without `?` is reported and does not fail | [`frontend/api/breaks.txt`](frontend/api/breaks.txt) |

**C#.** An addition is one line in `PublicAPI.Unshipped.txt`; the analyzer's code fix writes it
(`dotnet format analyzers DeviceChain.Sdk.csproj --diagnostics RS0016`, run from
`sdks/csharp/src/DeviceChain.Sdk`). A removal or a change is the old line, copied from
`PublicAPI.Shipped.txt` and prefixed `*REMOVED*`, plus the new signature as an ordinary line for a
change. The check also requires `PublicAPI.Shipped.txt` to be exactly the API the baseline release
shipped, so editing it by hand to hide a removal fails. Nothing is edited before a release is
tagged; in the commit after it, `hack/check-csharp-api.sh --promote` moves every Unshipped line into
Shipped and empties Unshipped (until then the check accepts the pre-release Shipped file and says
so).

**npm.** `frontend/api/*.api.md` is the public API of each package as the compiler prints it, one
file per package, committed. An intended change to the API rewrites it with
`hack/check-npm-api.sh --update` (build the packages first); the diff of that file is the review. The
same check compares the reports with the baseline release's, rebuilt from that release's sources, and
fails on a removal unless declared in `frontend/api/breaks.txt` (`<baseline-tag> <package> <id> <kind>
<reason>`, where the id is as the report names it: `.:Name` for an export, `exports:./subpath` for a
manifest subpath). It needs `npm ci` in `frontend/` and in `hack/api-report/`, which carries its own
TypeScript because the compiler the frontend pins has no API to read declarations with.

## Releasing a declared break, and removing a deprecated element

The pull request cannot know which version ships it, so two rules apply at release time.

- **The release must say so.** `hack/check-release-highlights.sh <tag>` (the release workflow's first
  job) lists every declaration still live against the release's baseline, the highest stable tag
  below it by semver (`hack/changelog-base.sh`, the same baseline the compatibility checks use)
  (`hack/api-declared-breaks.sh`, every surface above). Before 1.0.0 a live declaration needs
  `"breaking": true` in `.github/release-highlights.json`. From 1.0.0 it is refused unless the release
  is a new major.
- **The deprecation window.** An element may be removed only if it was marked deprecated at least two
  minor releases before the baseline. `hack/check-deprecation-window.sh` follows tagged GraphQL
  directives and directly readable npm, dcctl and C# deprecation markers back to the first release
  in which the element was continuously deprecated. For other removals, add a reviewed row to
  `hack/deprecation-evidence.tsv` with the declaration's surface, scope, coordinate and kind, the
  first stable release that deprecated the element, and the exact Markdown line from that release's
  published upgrade notes. Reviewers verify that the quotation covers the element and that the
  release first deprecated it. The gate verifies the quotation at the tag and applies the same
  two-minor window. It reports findings before baseline 1.0.0 and fails them from 1.0.0 onward.

- Prepare the baseline PR from a clean checkout with `bash hack/refresh-release-baselines.sh <commit> <version>`
  before the final tag exists. Exit 3 lists frozen writers to review. Add `--capture-fleet` on Linux
  to include fleet state, or run the capture separately before merging.
- **The previous-release schema snapshot.** The frontend check above reads a copy of the served
  schemas of the release being upgraded from. It is derived, never edited:
  `hack/previous-release-sdl.sh` rewrites it from the branch's baseline (or from the tag given), and
  CI's `api-compat` job re-derives it and fails on any difference. Once a release is tagged, refresh
  it on the branch that ships next (main after a minor, the release branch before a patch) and
  commit the result. Pull-request CI only warns while it is stale; the release workflow's first job
  runs `hack/previous-release-sdl.sh --check --strict` and refuses a release whose snapshot is not
  of its own baseline.

## Re-running merge queue checks

Wait for the workflow to finish. In `ci.yml`, use "Re-run failed jobs".
In `upgrade-gate.yml`, use "Re-run all jobs". The builder and the tests must
run in the same attempt because the artifact name includes the attempt number.

## Re-running a release whose chart is already published

Use GitHub's "Re-run failed jobs". The release packages each chart once, in the `chart-package` job,
and keeps the package with the run. A `chart` job that failed after it published its chart pushes the
same package again, finds its digest already on the tag, and succeeds.

Do not use "Re-run all jobs". Packaging a chart records the time, so packaging it again builds
different bytes. A published chart version is never replaced, and `hack/push-chart.sh` refuses them with
`already names sha256:...; refusing to replace it`.

A v2.0.0 release candidate is the exception: use "Re-run all jobs" there. Its checks must all belong
to one attempt, and that workflow restores the kept chart packages itself.

If the run's kept package is gone, that version cannot be finished: tag a new one, the next release
candidate, or the next patch for a stable tag. Do not delete or move the published tag to get around
the refusal.

## Commit & PR conventions

- Use clear, imperative commit subjects; conventional-commit prefixes
  (`feat:`, `fix:`, `refactor:`, `docs:`) are used throughout the history.
- Reference related issues in the PR description.
- Ensure CI is green and the CLA check passes before requesting review.

### What a pull request needs

- **Tests.** A bug fix includes a test that fails without the fix. A new behavior includes tests for
  it, and for the case where it should refuse. If you add a call to a helper, test the call site, not
  only the helper.
- **The license header** on every new source file (see [License headers](#license-headers)).
- **Docs, when behavior changes.** User-visible changes update the page under `docs/docs` that
  describes them. Docs are published in three languages, so see the next section.
- **A release-notes fragment, when operators should hear about it.** Do not edit
  `docs/docs/deployment/releases-and-upgrades.md` or its translations; add one new file under
  `docs/release-notes/unreleased/` instead (see [Release notes](#release-notes)).
- **A focused diff.** One logical change per PR, with a description that says why.
- **No private references in public text.** Do not cite internal design-decision numbers in
  anything the docs site, the npm or NuGet package descriptions, the Helm chart listing or console
  strings publish; the docs CI job runs a check that fails if you do. Say the thing itself, or link
  to a public page.

### Documentation and its translations

The docs are a Docusaurus site in `docs/`. English pages live in `docs/docs`. Spanish mirrors live in
`docs/i18n/es/docusaurus-plugin-content-docs/current` and Simplified Chinese mirrors in
`docs/i18n/zh-CN/docusaurus-plugin-content-docs/current`, at the same relative path as the English
page. A new or renamed English page needs both mirrors; CI checks that the three trees hold the same
files (`hack/check-docs-locale-parity.sh`) and reports (advisory) which Chinese and Spanish pages are
stale relative to their English source (`docs/scripts/check-translation-freshness.mjs`). If you cannot
write a translation, say so in the PR and a maintainer will help; do not leave the mirror out. After
translating a page, record it with:

```bash
cd docs && node scripts/check-translation-freshness.mjs --locale zh-CN --record <path/under/docs/docs>
cd docs && node scripts/check-translation-freshness.mjs --locale es --record <path/under/docs/docs>
```

Build the site before you push; the build fails on broken links and anchors:

```bash
cd docs && npm ci && npm run build
hack/check-docs-adr-refs.sh
hack/check-docs-locale-parity.sh
```

### Before tagging a release

For both release candidates and final tags, wait for a successful nightly CI run on the exact
commit or dispatch CI on a branch pointing at it with `gh workflow run ci.yml --ref <branch>`.
Check the run's head SHA and wait for `ci-complete` to verify full race coverage before pushing
the tag. A green merge queue run covers plain tests for every package.

Before a release candidate, also run the live test of the AI provider on the release branch with
`gh workflow run ai-live-nightly.yml --ref release/vX.Y`, and read its log. It needs the provider
key, which only `main` and the release branches can use, so no pull request runs it. The comment at
the top of `backend/services/event-processing/internal/ailive/live_test.go` says what it covers and
how to run it by hand.

### Release notes

The in-development version's notes are not written into the release-notes page by each pull
request: when every pull request edits the same two headings in three files, every merge makes
every other open pull request conflict. Instead, a pull request adds **one new file**,
`docs/release-notes/unreleased/<slug>.md`, with the target heading and the text in all three
languages:

```markdown
---
section: before-upgrade
---

## en

- **The thing.** What changed, and what an operator does about it.

## es

- **La cosa.** Qué cambió y qué hace el operador al respecto.

## zh-CN

- **该事项。** 发生了什么变化，以及运维人员需要做什么。
```

`section` is `before-upgrade` (action or knowledge needed before or during the upgrade) or
`whats-new` (everything else). The full rules are in
[`docs/release-notes/unreleased/README.md`](docs/release-notes/unreleased/README.md). Check a
fragment with:

```bash
python3 hack/assemble-release-notes.py --check
```

The docs CI job runs the same check and refuses a fragment with a missing language, an unknown
section, front matter that does not parse or a reference to an internal design-decision number.
Before a release, the release-notes pull request runs `python3 hack/assemble-release-notes.py`,
which inserts every fragment into the page in all three languages, in file-name order, and deletes
the fragments.

### The release page

The GitHub Release body is `.github/release-page.md`, written by hand in English and **replaced for
every release**, in the same pull request as `.github/release-highlights.json`. The page in the
repository is the last release's, and is the example to follow. In this order:

1. `## DeviceChain X.Y: ...`, then two or three sentences on what the release is for.
2. One line of links: `[See what is new...]`, `[Install]` and the upgrade notes.
3. `### ... to try first`: a few things a reader can do right away.
4. `### Upgrading from ...`: what can hurt, honest and short, then the upgrade notes again. Only a
   release that breaks nothing may leave it out.
5. `### Also in this release`: the rest by area, including what is still in Preview.

Write `{{upgrade-notes}}` where the address of the upgrade notes goes. The build fills it in and adds
the last line, the number of changes with a link to them; do not list commits. The release workflow's
first job refuses a page that is unfinished or for another version. A candidate uses its release's
page. Preview the result with `hack/build-release-notes.sh vX.Y.Z`.

## Reporting security issues

Please do **not** file public issues for security vulnerabilities. Email
**admin@devicechain.io** instead.

By contributing, you agree that your contributions are licensed under the
[Apache License 2.0](LICENSE) and covered by the CLA above.
