# DeviceChain — Repository Guide

## Repository layout

A Go monorepo using **Go Workspaces** (`go.work`, Go 1.27). `go.work` is the full module list; the layout is:

```
backend/
  core/                       shared library — entity, auth, messaging, config, rdb, graphql, secrets
                              (pluggable envelope-encrypted secret store, ADR-059)
  services/                   one module per microservice:
    device-management/        devices, device types + versioned device profiles (un-fused, ADR-045),
                              the typed relationship graph, alarm objects as level-state integrators
                              (ADR-057; detection/authoring now live in event-processing), event resolution;
                              inbound integrations (authenticated HTTP senders — a network server or a
                              webhook — holding a server-generated bearer token stored as a keyed digest,
                              scoped to device types, counted against a tier ceiling)
    user-management/          identities, per-tenant memberships, roles, two-tier JWT/JWKS; OAuth 2.1
                              authorization server (PKCE, RFC 8414/8707) securing MCP access (ADR-047);
                              tenant TIER — operator-defined packaging entity subsystems READ but never
                              redefine (governance ceilings + AI model entitlement, ADR-065); tenant
                              branding/white-label control record (ADR-038); membership SCOPES (the
                              "scp" claim, customer anchors) + a tenant's own members, invitations and
                              tenant-owned roles on its data plane, under no-escalation rules (ADR-081)
    event-management/         persists + queries time-series events (TimescaleDB hypertables;
                              data-lifecycle reconciler + measurement_rollups continuous aggregate, ADR-026)
    event-sources/            inbound device transports (MQTT/NATS), decode → pipeline; per-tenant
                              ingest rate limiting w/ platform-default ceiling (ADR-023)
    sparkplug-ingest/         opt-in Sparkplug B Host Application (ADR-069): connects OUT to per-tenant customer MQTT
                              brokers; the tenant comes from the configured connection, never from the topic; one leader by
                              lease (ADR-070). Shipped by `full`
    lwm2m-ingest/             opt-in LwM2M adapter over CoAP/UDP+DTLS (ADR-075): registration → presence, Observe →
                              telemetry, and commands down; tenancy bound to the authenticated DTLS identity; ONE serving
                              replica. Shipped by `full`
    device-state/             live last-known-state projection per device
    command-delivery/         persistent two-way command dispatch (typed command defs on the profile, ADR-043);
                              campaigns: scheduled, tracked fan-outs to a group (cron, calendar, holiday and
                              per-device solar triggers from core/schedule + core/solar), planned as cycles of
                              per-device elements dispatched through the batch path, claimed by compare-and-set
                              so every replica ticks and none leads
    dashboard-management/     dashboard CRUD + versioning (draft/publish/rollback); definitions are
                              versioned tenant resources stored as opaque JSON (ADR-039)
    notification-management/  alarm→human last mile: per-tenant policy, SMTP + webhook adapters,
                              HA-safe escalation scheduler (ADR-017)
    event-processing/         DETECT + REACT pipeline extracted from device-management (ADR-051); the
                              SOLE live alarm engine (measurement evaluator retired, ADR-057 cutover).
                              Resolved-events tap → keyed-streaming CEL detection core (owned, cel-go
                              predicates) → REACT actions (raise-alarm, send-command). Rules authored on
                              the profile as forms, on a visual automation canvas w/ replay preview (ADR-053),
                              or by a natural-language "Describe" door that compiles via ai-inference (ADR-056)
    outbound-connectors/      dedicated REACT outbound sink (ADR-060): durable NATS consumer of the REACT
                              connector-dispatch stream → hand-rolled SSRF-hardened httpCall webhook +
                              publish to MQTT (incl. ws/wss)/Kafka/AWS-SNS/AWS-SQS over a versioned
                              Connector entity, through clients the service owns (paho, franz-go,
                              aws-sdk-go-v2 from a literal config) that ALL dial through the core/egress
                              guard — Kafka's advertised brokers included; secret-authed (ADR-059) +
                              per-tenant egress-governed (ADR-023)
    ai-inference/             opt-in inference service (ADR-056): drafts a DETECT rule from natural language and
                              runs it through the SAME cel-go compiler (bounded compile/repair loop) — AI proposes,
                              compiler disposes, never in the replay-correct path. Operator-registered AIProviders
                              w/ write-only key handles; external use per-tenant opt-in + fail-closed; the model in
                              use is a (tenant,function)→model assignment falling back to the tenant TIER's default
                              (ADR-065) — server never infers a default, no menu ⇒ no model. Two GraphQL planes:
                              tiny tenant data plane (inferRuleCandidate) + identity-token /admin/graphql
    automation/               opt-in Preview home of the intent layer: Rdb + GraphQL on core/service, no broker.
                              Serves automationInfo (core/intent's limits + compiler build) and the intent
                              resource behind the STRICT tenant lifecycle gate, and runs the reconciler that
                              evaluates published intents; an intent acts only where device-management's
                              instance and tenant switches (both off by default) and the intent's own
                              permission all allow it; mints only
                              through the area-bound endpoint (subject fixed to the literal "automation",
                              tenant:read and device:read on separate clients). Shipped by `full`
    mcp/                      opt-in OAuth 2.1 Resource Server exposing read tools (devices, state,
                              telemetry, alarms, commands, intents) and Preview PROPOSAL tools (alarm action,
                              command, bulk change, intent — a person approves each one in the console, MCP
                              has no approval tool) to AI agents over MCP, fronting per-area GraphQL
                              under the caller's own token — no service token, confused-deputy red line (ADR-047)
    update-management/        OTA area: the immutable per-tenant artifact catalogue (declare / inspect / retire
                              over GraphQL, digest stored as text) with a streaming `PUT /updates/artifacts/{token}/content`
                              that authenticates before reading the body, caps size before and during the stream, and
                              verifies size + SHA-256 (a mismatch deletes the object); signers and pinned signatures;
                              append-only device assignments driven by the core/ota attempt reducer over the device's
                              desired/reports channels; and a capability-gated, range-resumable download endpoint
                              (`GET /updates/download/{artifact}?cap=`). Shipped by `default` and `full`; opt-in
                              on the reduced profiles (`--enable-area update-management`)
  fleet/                      the provider console's server side, NOT a tenant area: fleet data model, single-writer
                              protocol per cluster, and the Provider Preview API (inventory, adoption,
                              management) over a database of its own
  edge/dc-edge-agent/         standalone store-and-forward agent for a site (ADR-068): terminates device MQTT
                              locally, captures durably, forwards to the cloud; no Kubernetes, no rules
  admin/dc-broker-admin/      hook Job that alone creates and changes JetStream streams and KV buckets
  broker/dc-nats-server/      the DeviceChain broker image (device certificate login)
  sims/dc-simulator/          the simulators behind `dcctl sim` and the demo scenarios
  k8s/                        controller-runtime operator (Instance CRD; tenants are control-plane DB rows, ADR-033)
  cli/                        dcctl — install/bootstrap/destroy + admin tooling
  tools/                      maintainer-only Go tools, in the workspace but not shipped, among them:
    migrationdiff/            golden-schema differ behind `hack/migration-diff.sh` (CI gate)
    drdrill/                  the ADR-028 restore drill's measuring instrument — seeds a secret
                              through the real API, then proves it still decrypts after a
                              restore into a cluster rebuilt from a root-key escrow artifact
deploy/                       Helm chart (deploy/helm) + OpenTofu (deploy/opentofu: one
                              directory per ROOT, over a shared modules/ tree)
frontend/                     npm workspace (React 19 + Vite + Tailwind + shadcn/ui, client-preset codegen):
                              apps/console (authoring — canvas editor, versioning, synthetic preview, slot
                              authoring, export) + apps/dashboard (the /dash app — a VIEWER-ONLY reference
                              external embedder with its own login) + apps/fleet (the provider console) +
                              apps/board-replay (plays a recorded board, e.g. embedded in a page) +
                              apps/host-widgets (the widget set the hosts share: built-ins plus installed
                              extension packages) + apps/widget-lab (local bench for a custom widget, not
                              shipped) + packages/{client,dashboards,widgets} (SDK, dashboard runtime +
                              slot/binding-manifest model, ECharts widgets; ADR-039) + packages/widget-sdk
                              (the public contract for custom widgets) + packages/brand (brand tokens)
sdks/                         csharp (.NET client SDK), unity (package over it), python (device SDK, Preview,
                              not published to a package index)
examples/                     runnable samples (reference OTA and certificate devices, LoRaWAN, widgets, ...)
docs/                         Docusaurus site
hack/                         license headers, dev scripts, and the VALIDATION RIGS — `ha-rig.sh`
                              (ADR-020 messaging HA), `dr-rig.sh` (ADR-028 root-key restore;
                              `DC_DRRIG_AREAS=automation` adds the area-enabled variant: a DRAFT seeded
                              before the disaster, the area's four Secrets, login, readiness, draft and
                              mint judged straight after the recovery bootstrap, then its credentials
                              removed and repaired by `dcctl upgrade`, with a no-upgrade control and a
                              recovery bootstrap whose area repair is planted out; it shares its judges
                              with `intent-rig.sh` through `hack/lib/area-rig.sh`; its opt-in
                              `fences` stage restores a pre-deletion registry beside the latest
                              events, which bootstrap must hold before Helm, with a planted-out
                              check that must turn it red; run it when restore_fences.go changes),
                              `tofu-rerun-rig.sh` (a failed install recovers on re-run; run it when
                              the kubernetes provider pin moves — needs kind, no DeviceChain images),
                              `ota-rig.sh` (the reference device in examples/ota-device takes a
                              signed update from a dcctl-built instance on its own kind cluster, seven
                              planted defects N1-N7, a maxInFlight=1 rollout, then the failure matrix M1-M8,
                              whose last case is a rollout inside a maintenance window; run it on every
                              release candidate)
                              and `x509-rig.sh` (certificate devices, pinned and registered on first
                              connect, connect through the DeviceChain broker image of a default
                              instance on its own kind cluster and have their telemetry stored; nine
                              planted defects N1-N9, each judged by the callout's own counters, the
                              device's refusal and the store; then OCSP against a live responder
                              (N11-N17), a renewal onto a new key (N18-N23), events over HTTPS
                              (N24-N28) and LwM2M (N29-N32); run it whenever the broker image, the auth
                              callout, the HTTPS device listener, LwM2M security or core/x509trust changes)
                              and `decoder-rig.sh` (a codec-less LoRaWAN network server posts raw frames
                              through the ingress; a tenant payload decoder turns them into stored
                              readings, a paired broken decoder records DECODE_FAILED and shows in the
                              decoder health, a planted-broken-decoder control turns the stored-count
                              check red, `mixed` parks uplinks while nothing reads their stream, and
                              `mqtt` turns mqttDeviceUplinks on and off in upgrades of their own and
                              proves a device's own payload on its broker connection: refused while
                              off and on another device's topic, decoded exactly, over-cap and
                              no-decoder payloads on failed-decode, and a hanging device-management
                              not stalling ordinary events, each with a planted defect; run it
                              whenever the decoder pipeline, its streams or the device grant change)
                              and `harborpulse-rig.sh` (one compressed harborpulse sim day judged by
                              cmd/scenario-verify, beside twenty-one planted defects that must each turn their
                              own invariant red (groups, campaigns and the maintenance window among
                              them); its signed webhook, MQTT bulletins and mail go to an
                              in-cluster cmd/scenario-sink the instance's egress allowance admits; run it
                              whenever the scenario, its rules or the verifier change)
                              and `intent-rig.sh` (the automation area's lifecycle on its own kind
                              cluster: a second enable is a no-op, disable leaves no credential and keeps
                              the rows, a mint after disable is refused and counted, re-enable brings new
                              credentials over the same data, a purge reaches a disabled area, and a
                              restore that lost the login or the Secrets is named and repaired by
                              `dcctl upgrade`; and, since v1.12, that a published intent is evaluated in
                              SHADOW exactly as a ledger of the planted fleet says (status, plans, STATUS
                              journal, shadow report, and since v1.13 the events feed, whose polls write
                              nothing), that nothing is actuated (no bulk change, line,
                              command or desired-record write), that retiring it leaves the devices alone
                              (S6), and that a disabled area evaluates nothing and ticks again when
                              re-enabled (S7); twenty-seven planted defects (N1-N25), each judged by the
                              same function as the clean run and each marked per expectation at the commit
                              it ran on, and `selftest` feeds every judge recorded good and bad evidence
                              with no cluster. DC_INTENT_RIG_REQUIRE_ALL defaults to 1: a skipped stage
                              fails the verdict. Run it whenever area lifecycle, the area-bound mint, the
                              area's role or Secrets, the intent lifecycle or the reconciler change, and on
                              every release candidate)
                              and `sharelink-rig.sh` (dashboard share links on their own kind cluster:
                              S-ROLL installs the previous minor with its own dcctl and upgrades under an old-pod
                              overlap, then enables links and reads a board, readings and history
                              through one; S-LOG walks the viewer and every public status and proves no
                              credential reaches the ingress, frontend or service logs; S-HDR judges the
                              security headers on the viewer and on every API status, 429 and 503
                              included; seven planted defects N1-N7, the dashboard-management and frontend
                              ones built from a patched copy in the work dir, each judged by the clean
                              run's function, and `selftest` with no cluster. Run it on every release
                              candidate and whenever share links, the viewer, nginx.conf or the ingress
                              change).
                              `replay-rig.sh` (failed-event replay on its own kind cluster: dcctl switches
                              it on, a device's own MQTT reading fails, is replayed once and then as a
                              duplicate, replay goes off and on again and refuses the older failure, and
                              deleting the tenant leaves no row; each check is shown red on a planted
                              defect, and `selftest` needs no cluster. Run it on every release candidate
                              and whenever replay, its switch or the failure archive change).
                              `unit-swap-rig.sh` (device replacement on its own kind cluster, from a
                              patched copy of the tree with the feature switched on: a queued and an
                              unanswered command, a campaign element, an open firmware assignment and an
                              absence rule's command from before the swap must never reach the new unit,
                              whose one unbroken subscription must then receive a fresh command and
                              update; device-management is killed in the middle and both owners close
                              twice; two planted swaps. A stage whose piece is missing, or a run that used
                              a rig stand-in, is BLOCKED, never passed; `selftest` with no cluster. Run it
                              whenever the replacement, its owners or the unit checks change).
                              `claims-release-qualification-rig.sh` (#4363: the release-candidate gate for
                              claims enforcement, run by the release workflow's `candidate-claims` job and by hand on
                              the Linux/amd64 drill VM: one fresh install of the
                              exact candidate on its own kind cluster, two tenants; one uses the SHADOW paths
                              readiness asks for and is activated, the same held command batch is refused there
                              and accepted in the other tenant, succeeds after the hold is released, and the
                              tenant returns to SHADOW; ten judges, each with planted defects that turn only it
                              red, all offline in `selftest`. Only `run` writes the receipt and its companion;
                              `rehearse` takes the same steps on an installed
                              instance and writes none. Run it on every release candidate and whenever claims enforcement, its
                              judges or the stamped verdict change).
                              `provider-console-rig.sh` checks the stamped private rollout, enrollment,
                              publication, both sign-ins, project isolation, revocation, databases and
                              unchanged observer and ordinary instance on its own kind cluster.
                              `cells-rig.sh` runs two kind clusters with one instance on each and a Fleet with its
                              own database on neither: with one cluster's node paused, and again with Fleet stopped, a
                              customer of the other signs in, reads their device and stores a reading; Fleet shows the
                              paused cluster stale within a minute, keeps the other current, refuses to place a tenant
                              on the paused one and places one on the other, and no saved placement moves. Four planted
                              defects (a sign-in that needs Fleet, a client that falls back to the other cluster, a Fleet
                              that reads the clusters in turn, and one that ignores how old its observation is) each turn
                              their own judge red, and `selftest` runs the judges offline. It needs about 60 GB free. Run
                              it on every release candidate and whenever Fleet's placement routes, cluster readers or
                              observation freshness change.
                              `ui-check.sh` looks at a RUNNING instance's console in a real browser (phone widths,
                              an assistant's approved command, a drafted solution); run it on every release candidate.
                              All need a real cluster for live runs, and all carry a NEGATIVE
                              CONTROL: a check is worth nothing until it has been shown to fail
_legacy/                      archived pre-migration SiteWhere code — NOT in the workspace, not built; do not edit
```

## Shared patterns — check before you write a helper

Read the matching practice in [backend/PRACTICES.md](backend/PRACTICES.md) before you choose or write a
helper. For a helper, retry loop, chunking loop, cache or lock sequence, look the need up in
[`backend/core/PATTERNS.md`](backend/core/PATTERNS.md): SQL `IN` lists and batch lookups, row locking,
consistent reads, stale writes, the database clock, per-tenant sweeps, Postgres error classification. The
project skill `devicechain-shared-patterns` (`.claude/skills/`) carries the same catalog and loads on those tasks.
The catalog is generated from the `Pattern:` block in each package's doc comment, so a new shared helper in
`backend/core` adds its block (format: `backend/tools/patterns/block.go`) or an explicit `Pattern-exempt:`
marker, and `hack/check-shared-patterns.sh` fails a stale catalog or a package with neither.

## Planning & decisions — read before proposing architecture

> **`.agent-os/` is a gitignored symlink to a private planning workspace** — it exists only in
> maintainer checkouts, not in a public clone, so the paths below resolve only when that workspace is
> linked. The durable architectural rationale is cited inline across the codebase as `ADR-0xx`.

**🔴 Never cite an ADR in published documentation.** ADRs live in the private strategy repo, so a
reader of the docs site cannot follow the reference — `(ADR-025)` is a dead citation dressed as a
source, and it advertises a repo nobody outside can open. The line is not "is this file public?"
(the whole repo is public) but **"does a reader of the published site see this?"**:

| Where | ADR references |
| --- | --- |
| `docs/docs`, `docs/i18n`, `docs/blog`, `docs/src`, the website | ❌ never |
| `frontend/packages/*/package.json` `description`/`keywords` — these publish to npmjs.com | ❌ never |
| `deploy/helm/*/Chart.yaml` + the chart `README.md` — Artifact Hub renders these as the chart's listing | ❌ never |
| `sdks/**/*.csproj` `<Description>`/`<PackageTags>` — these publish to nuget.org | ❌ never |
| Console/dashboard **UI strings** (`src/i18n/locales/**`) | ❌ never |
| Source comments, `hack/`, the rest of `deploy/`, READMEs, `docusaurus.config.ts` | ✅ expected — this is the convention above |

Say the thing itself instead, or link to a public page: `secured at the broker (ADR-025)` →
`secured at the broker`; `[ADR-026](../concepts/architecture.md)` →
`[data lifecycle](../concepts/architecture.md)`. Enforced by `hack/check-docs-adr-refs.sh` in the
`docs` CI job — and remember both locales, since `docs/i18n/es` mirrors every English page.

🔴 The chart row is **prose only**, and the boundary is deliberate: `values.yaml`,
`values.schema.json` and `templates/` are packaged too, and Artifact Hub does expose them under its
Values and Templates tabs — but they are chart SOURCE, browsed the way this public repo is browsed,
and they carry ~90 ADR references today. The guard does not check them.

There is one exception the guard also cannot see, so keep it in mind by hand: a `{{ fail }}` message
in `templates/` is **printed to whoever runs `helm install`**, which makes it served prose no matter
which file it lives in. The three that cited ADRs have been rewritten; write the next one that way.

Source-of-truth planning docs (maintainer-only) live under `.agent-os/product/`. Consult them before
designing anything non-trivial; the codebase follows the ADRs.

- **decisions.md** — ADRs (the "why"). Referenced throughout as `ADR-0xx`.
- **roadmap.md** — only **open** (`[ ]`) and **in-progress** (`[~]`) work, organized by phase.
- **shipped.md** — delivered features (the `[x]` log).
- **mission.md** / **mission-lite.md** / **tech-stack.md** — product framing and stack rationale.

The product/strategy narrative docs can be reconciled with the `/sync-product-docs` skill.

## Build, test, and lint (these are the CI gates — run before committing)

Go — **run these with a MODULE as the working directory, not the repo root.** CI does exactly
that (small modules share a job but each command still runs inside its module), and the root is not a Go
module, so the root-level forms do not do what they look like they do:

- `go build ./...` from the root **fails outright** — `pattern ./...: directory prefix . does not
  contain modules listed in go.work or their selected dependencies`. So does `./backend/...`: a
  `./…` pattern has to start inside a module, and no single one spans the workspace. (`go build all` does
  span them, but `all` in a workspace means every module *and every dependency*, so it builds every
  dependency tree in the workspace to tell you about your own code. Not the gate you want.)
- `gofmt -l .` from the root **prints 8 files** — all under `_legacy/`, the archived pre-migration
  tree that is deliberately not maintained. A gate documented as "must print nothing" that never
  prints nothing teaches you to ignore it, or to reformat an archive you were told not to edit.

```bash
cd backend/core     # ...or whichever module you touched
gofmt -l .          # must print nothing
GOWORK=off go mod tidy -diff   # must print nothing — the workspace hides an untidy go.mod
go build ./...
go vet ./...
go test ./...
```

🔴 **`backend/cli` and `backend/k8s` need `KUBEBUILDER_ASSETS` set, or their tests FAIL.** The
chart is installed into a real API server for every profile dcctl renders
(`backend/cli/bootstrap/apiserver_render_test.go`), and the operator's CEL rules are checked by one
(`backend/k8s/controllers/instance_cel_test.go`), so those tests start a local `kube-apiserver` +
`etcd` and fail — deliberately never skip — without the binaries. CI sets the variable for exactly
these two modules (`envtest binaries` step). From the repository root, before the per-module
commands or the sweep:

```bash
cd backend/k8s && make envtest
export KUBEBUILDER_ASSETS="$(bin/setup-envtest use "$(sed -n 's/^ENVTEST_K8S_VERSION[[:space:]]*=[[:space:]]*//p' Makefile)" -p path)"
cd -
```

On Windows neither suite is built: envtest does not compile there at the pinned controller-runtime,
so `apiserver_render_test.go` carries `//go:build !windows` (the rest of `bootstrap` still builds,
and CI's `go vet (windows)` step keeps it that way), and `backend/k8s/controllers` does not build.

🔴 **`backend/fleet`'s real-Postgres tests are behind the build tag `fleetpg` and need `DC_FLEET_PG_DSN`.**
The fleet schema and its writer-exclusion protocol are row locks, triggers, partial indexes and roles,
which SQLite cannot test. Point the variable at any throwaway Postgres superuser URL and run the tagged
suite; under the tag a missing or unreachable DSN **fails** the test, it never skips. Without the tag the
files are not compiled, so the sweep below is unaffected. CI runs it inside `hack/migration-diff.sh verify`
on both supported Postgres majors and requires a non-zero count of passed `TestFleetPG*` tests
(`hack/check-fleetpg-count.sh`), so a mistyped tag cannot go green over nothing:

```bash
cd backend/fleet && DC_FLEET_PG_DSN='postgres://postgres:postgres@127.0.0.1:5432/postgres?sslmode=disable'   go test -tags fleetpg -count=1 ./...
```

Full sweep before committing — the workspace enumerates its own modules, so this needs no list to
keep in step with `go.work`. **Save it to a file and run it; do not paste it into your shell** (it
ends in `exit`). The details below are load-bearing, and they are the same trap in different
clothes:

- `gofmt -l` **exits 0 even when it names files**, so its OUTPUT is tested, not its status.
- `-count=1` is not belt-and-braces. Several tests read files **outside their own module** — the
  served GraphQL SDL (`loadtest/documents_test.go`), the other module's source
  (`cli/sim/handshake_lockstep_test.go`) — and Go's test cache does not track those, so a cached
  PASS survives a schema edit that must fail. CI already passes `-count=1`; this sweep did not, which
  made the check a maintainer is told to run the one that lies.
- the loop records `rc=1` rather than just printing `FAILED:`. `… || echo "FAILED: $m"` — the
  obvious way to write it — makes the loop's status that of the last `echo`, i.e. always 0. Every
  module could fail and the sweep would still exit green, which is precisely the gate-that-cannot-
  fail it exists to be.
- it **checks that `go.work.sum` matches what is staged.** A `go` command in workspace
  mode does not fail on a missing hash — it quietly APPENDS it — so an incomplete `go.work.sum`
  builds, vets and tests green and shows up only as an uncommitted line. That line is never noise,
  whenever it was appended (by this sweep, an earlier build, your editor's language server): it is
  the workspace saying the committed file was not enough, and CI's `workspace sum is complete` step
  fails the job of every module whose build needs it (#1135 lost a CI cycle to exactly one). The
  check is `hack/check-go-work-sum.sh`, the same script that step runs. If it fails, commit
  `go.work.sum` — or `git add` it, which is how you tell the check you mean the edit.
- it **checks every module is tidy on its own** (`hack/check-go-mod-tidy.sh`). Every other step
  builds through `go.work`, where a module's own requirements are not what gets built, so a go.mod
  left behind by a core bump, still listing a dependency the code dropped, or marking a direct
  import `// indirect`, builds, vets and tests green. The check resolves each module with
  `GOWORK=off`, as CI's `go.mod and go.sum are tidy` step does, and prints the command that fixes
  what it finds. It exits 2, not 1, when it cannot decide: `go mod tidy -diff` itself exits 1 for
  both drift and a module it could not resolve, so its status alone is not a verdict.

```bash
# needs KUBEBUILDER_ASSETS exported (see above), or backend/cli and backend/k8s fail
rc=0
root="$(git rev-parse --show-toplevel)"
for m in $(go list -m -f '{{.Dir}}'); do
  ( cd "$m" || exit 1
    fmt="$(gofmt -l .)"; [ -z "$fmt" ] || { echo "not gofmt-clean:"; echo "$fmt"; exit 1; }
    go build ./... && go vet ./... && go test ./... -count=1
  ) || { echo "FAILED: $m"; rc=1; }
done
"$root/hack/check-go-work-sum.sh" || rc=1
"$root/hack/check-go-mod-tidy.sh" || rc=1
exit "$rc"
```

🔴 **Then run `hack/pre-pr.sh` before pushing.** A green per-module gate says nothing about the repo-wide
guards (data-access, docs ADR/locale parity, sdldesc, published SDL, apiprobe sweeps, core/test repo scanners,
the purge catalog, ci-select, release notes, alert runbooks, dashboards, egress, helm, shellcheck/actionlint);
it runs CI's own commands for those, selected by the diff against origin/main (`--all` forces every one,
`--list` names them), and a check whose tool is missing prints SKIP — not verified, CI will still run it.
Under mcp-gate the same script is the `run_prepr` tool (offline container: no helm/node/shellcheck there).

This sweep and the `go` CI job now cover the same set, and they do so for the same reason: both
derive the module list from `go.work` rather than from a glob of directory names. That was not
always true — CI's discovery used to glob `backend/{cli,core,k8s,edge/*,services/*,sims/*,tools/*}`,
which silently omitted `deploy` (`deploy/assets.go`, the module embedding the chart and the
OpenTofu tree into dcctl), so no CI job built, vetted, tested or scanned it. The one thing to know
about the derived matrix: an empty or truncated module list would run *zero* jobs and report green,
so the discover step cross-checks its count and exact membership against a second, independent
parse of `go.work`. `hack/ci-go-batch.py` also proves the full batches partition that module list
without omissions or duplicates, before narrowing them to ci-select's selected legs. The checked-in
`hack/ci-go-durations.json` uses historical full-race timings. Regenerate it from successful nightly or dispatched
run timing records with the command in its `regenerate` field, then review and install `durations.new`.
The queue keeps the same batches and runs their plain tests without the race phase. Split, envtest, slow and unmeasured modules keep independent jobs; small modules
share deterministic batches within their cache groups, with per-module log groups and summaries.
Bootstrap uses six shards. To generate its longest-first weights, run `python3 -I hack/ci-go-batch.py bootstrap /path/to/timings.jsonl`
with complete nightly or dispatch artifacts and review the result before installing `hack/ci-bootstrap-ms.json`.
Selected slow PR legs run D23 on a separate runner. `ci-complete` checks the plain and race receipts against discovery's plan.
Successful Go jobs publish setup, cache outcome, planned race scope and phase durations in `go-timings.jsonl`.

Other areas:

```bash
# dcctl
cd backend/cli && make build

# frontend
cd frontend && npm ci && npm run codegen && npm run typecheck && npm run build

# C# SDK (public .NET/Unity client SDK — sdks/csharp, ADR-035 slice 3; AOT/IL2CPP-safe)
# An SDK installed by dotnet-install.sh lands in ~/.dotnet and is NOT on PATH. When it is missing
# the shell helpfully suggests `snap install dotnet`, which installs a SECOND SDK alongside the one
# already there — check `ls ~/.dotnet/dotnet` before believing "not found" means "not installed".
export PATH="$HOME/.dotnet:$PATH"
cd sdks/csharp && dotnet build -c Release && dotnet test -c Release

# Unity package tier-1 check (sdks/unity, ADR-035 slice 4): compile the package C# against real
# UnityEngine reference assemblies in both platform branches — no Editor/license needed.
sdks/unity/tools/UnityCompileCheck/compile-check.sh

# helm
# The chart requires an instance root key (ADR-059) in every profile —
# user-management seals the JWT signing key under it — so a bare render needs a
# throwaway one. dcctl bootstrap mints the real one.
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

## Conventions

- **Schema/migrations — two rules, and they are not negotiable:**
  1. **A migration declares its OWN structs, never the live models.** A migration's shapes are a
     snapshot of a point in time; the live models are the current incarnation of the same datatypes.
     A migration that points at a live model is silently rewritten whenever that model changes — which
     breaks *fresh* installs (`column already exists`) while every existing database applies cleanly
     and looks healthy. Seeds count: insert through the snapshot, with literal values.
  2. **Never edit an existing migration — and that now includes the baselines.** The pre-GA flatten is
     **done** (it shipped before v1.0.0): every area's chain has been collapsed into one frozen `NewBaselineSchema()` built from its
     own snapshot structs (`baseline.go` + `baseline_snapshot*.go`), each table created once with no
     `ALTER`s inside it and no version suffixes. A schema change from here **appends** a new migration
     that declares its own snapshot of just what it touches; a baseline is never edited and its snapshot
     types are never "updated" to match the live models. Anything appended must be individually
     re-runnable, since migrations run with `UseTransaction:false` and replay from the top after a
     failure. Consequence: from v1.0.0 a database **always upgrades in place** — an instance is never
     recreated to take a release (`dcctl install` then `dcctl upgrade`), so a schema change is an
     appended migration and nothing else. (Instances built before the flatten were recreated, not
     migrated onto a baseline; that was pre-GA only and ended with v1.0.0.)

     🔴 **ONE baseline has been edited on purpose, and the bar it cleared is the rule, not the
     exception.** event-management's could not survive its own replay, which before v1.0.0 meant a
     crash-loop with `destroy` + `bootstrap` as the remedy and from v1.0.0 on would have meant a
     permanent trap — a released instance cannot be told to destroy itself. It was re-cut (#874),
     and what made that legitimate is that the edit changed **re-runnability only**: `verify` and
     `replay` together proved the resulting schema **byte-identical** on both Postgres majors
     (normalized-identical, in this harness's sense), so no golden moved and no instance needed
     recreating. That is the bar for the next one. An edit that changes what a fresh install
     BUILDS is still the thing this rule exists to prevent, because it is silently rewritten for
     new installs while every existing database looks healthy — prove the schema does not move, or
     append instead.

     🔴 **The bar is DDL-ONLY, and that restriction is not a formality.** `verify` compares
     `pg_dump --schema-only`, so it **captures no ROWS** — the blind spot documented two
     paragraphs below. A migration that SEEDS can therefore have its literals edited, pass
     `verify` and `replay` cleanly, and still change what a fresh install ends up holding. If the
     migration writes rows, the bar is not met by those two gates alone: it also needs its seed
     test to show the values did not move (`user-management/schema/baseline_seed_test.go` is the
     worked example), or it appends.

  `hack/migration-diff.sh verify` is the ONLY thing that exercises the migrations at all (the unit
  tests AutoMigrate live structs on SQLite and never run a chain). It runs in CI, on both supported
  Postgres majors. 🔴 **Know its one blind spot: it compares `pg_dump --schema-only`, so it captures no
  ROWS.** A baseline that creates every table perfectly and seeds nothing passes with every area green —
  which is why a folded seed needs its own test asserting the values were written
  (`user-management/schema/baseline_seed_test.go` is the worked example). It *can* see hypertables and
  continuous aggregates, via a catalog probe added for exactly that reason. Maintainers: the reasoning,
  the recipes and the gorm traps are in `.agent-os/product/data-modeling.md`.
- **Post-1.0 compatibility (v1.0.0 shipped 2026-11-01):** served interfaces are bound by the published
  [versioning policy](docs/docs/deployment/versioning-policy.md) — the device wire (MQTT/HTTP payloads,
  topic/subject layout, credential types), the GraphQL schemas, the public npm exports, the C# SDK and
  `dcctl` commands/flags. Not every model is frozen: Helm values, the instance config document, and
  metric/alert names may move in a minor if its notes say so.
  - **No removal or rename in a minor or patch.** A minor adds (fields, operations, optional settings,
    migrations) and deprecates; it never removes or renames, changes a type, makes an optional argument
    required, or changes what an existing field returns. Removal happens only in a major, after the
    deprecation has lasted at least two minors. Deprecate a GraphQL field/argument with
    `@deprecated(reason: "...")` naming its replacement; a deprecated flag, export or setting is documented
    as deprecated in the release notes. A deprecated thing keeps working exactly as before.
  - **Upgrades are in-place and ROLLING** (old and new pods overlap), so a column or table drop is
    **expand/contract**: the release that stops needing it stops reading AND writing it (old pods still
    running must survive), and a later major **appends** the drop. A new column is added nullable or with a
    default so the old pods' writes still succeed. There is no downgrade.
  - **Every deprecation gets an upgrade-notes line** in that release's section of
    `docs/docs/deployment/releases-and-upgrades.md` — written as a fragment (next bullet).
- **Release notes go in a FRAGMENT, never in the page.** A PR adds one new file
  `docs/release-notes/unreleased/<slug>.md` (`section: before-upgrade|whats-new` front matter, then
  `## en`, `## es`, `## zh-CN` bodies; format in that directory's `README.md`) and does **not** edit
  `releases-and-upgrades.md` or its es/zh-CN mirrors — every such edit conflicts every other open PR,
  and each refresh costs a full CI run. Only the release-notes PR before the freeze runs
  `hack/assemble-release-notes.py`, which folds the fragments into all three pages and deletes them.
  `--check` (in the `docs` CI job) refuses a missing locale, an unknown section or an ADR reference.
  - Unserved internals (unexported code, in-process types, anything no covered interface exposes) are still
    free to cut over decisively; do not add compat shims for a shape nothing outside the process sees.
- **Fail closed:** typed config rejects unknown/invalid keys at startup; the DB tenant-scope callback
  rejects any tenant-scoped query with no tenant in context.
- **Unimplemented must fail loudly — never return a plausible value.** A stub that returns a zero
  value, `nil`, or "valid" is indistinguishable from a working implementation at every call site, so
  the gap surfaces as wrong DATA rather than as a missing feature, far from the code that is
  missing. The worked counter-example is in a dependency: `s2.Loop.Validate`'s crossing check is
  commented out upstream behind a TODO, so it answers **valid** for a self-intersecting ring — and a
  ring with no well-defined interior then answers containment confidently and arbitrarily. Nothing
  about that answer looks wrong, which is why `core/geo/ring.go` exists to cover the hole. The shape
  to copy is `connectorspec.ErrUnsupportedType`: a connector type may be a valid, creatable
  vocabulary member whose publish client has not shipped in this build, and dispatching one is a
  **terminal, dead-lettered** outcome — recognized but not executable — never a silent drop.
- **Multi-tenancy:** a single shared set of services serves all tenants; isolation is enforced at the
  storage (`tenant_id` predicate) and messaging (per-tenant subjects) layers, not by per-tenant pods.

## Forked dependencies

None. `github.com/graph-gophers/graphql-go` was carried as a fork (`devicechain-io/graphql-go`) because
upstream silently discarded input-object entries the schema does not define when the value arrived
through a **variable** — a fail-open, since every real client sends variables. Upstream v1.10.3 carries
the fix, so the fork, every module's `replace`, and the CI guard were retired.

The behaviour is still pinned by `TestUnknownInputFieldIsRejected` and `TestValidInputIsNotRejected` in
[backend/core/graphql/unknown_input_fields_test.go](backend/core/graphql/unknown_input_fields_test.go).
Keep both: the first is the regression guard, the second is the counterweight (rejecting unknown fields is
only safe while well-formed input still passes untouched). Dependabot now tracks graphql-go like any other
dependency.

## License headers

DeviceChain is licensed under **Apache License 2.0** (see [LICENSE](LICENSE) and [NOTICE](NOTICE)).

**Every source file must begin with this two-line SPDX header:**

```go
// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
```

Notes:
- Copyright is held by **"The DeviceChain Authors"** — there is no single corporate owner. Do not add a year and do not attribute to any individual or company.
- New `.go` files **must** include the header (followed by a blank line, then the build tags / `package` clause).
- For files with `//go:build` constraints, the header goes **above** the build tag, separated by a blank line.
- Generated code carries the same header. The controller-gen boilerplate lives at
  [backend/k8s/hack/boilerplate.go.txt](backend/k8s/hack/boilerplate.go.txt); keep it in sync with the header above.

To apply or check headers in bulk:

```bash
# add header to any missing files
go run github.com/google/addlicense@latest -f hack/license-header.txt backend

# verify all files have it (CI will enforce this)
go run github.com/google/addlicense@latest -check -f hack/license-header.txt backend
```

(The CI `license` job enforces this on every PR and push to `main` — see
[.github/workflows/ci.yml](.github/workflows/ci.yml). It checks Go + hand-authored
GraphQL/proto sources; controller-gen-generated YAML and the operator Dockerfile are
excluded because a header would drift away on every regeneration.)
