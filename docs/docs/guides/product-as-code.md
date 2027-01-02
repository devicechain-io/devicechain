---
sidebar_position: 16
title: Product as Code
---

# Product as Code {#product-as-code}

You can keep a tenant's product in git. `dcctl product export` writes the device types, device
profiles, dashboards, outbound connectors and inbound integrations of a tenant to a directory of
files. `dcctl product plan` shows what applying those files would change, and `dcctl product apply`
makes a tenant hold them. Use it to promote a product from a development tenant to production, to
review a change in a pull request, or to catch a tenant drifting from what is committed.

The command tree and bundle format are covered by the [versioning policy](../deployment/versioning-policy.md) from v1.10; the bundle format keeps the version `product.devicechain.io/v1alpha1`.

The commands talk to the same tenant GraphQL API as the console, as the identity you sign in with.
The server authorizes every call, so you need the permissions the console would need to make the
same changes.

## Export, plan, apply {#workflow}

```
dcctl product export ./acme --tenant acme --email you@example.com --password '<password>'
git add acme && git commit -m "Snapshot the acme product"

dcctl product plan  ./acme --tenant acme-prod --email you@example.com --password '<password>'
dcctl product apply ./acme --tenant acme-prod --email you@example.com --password '<password>'
```

`export` writes to a directory that is empty, absent, or already a bundle (it holds a
`product.yaml`). Re-exporting into a bundle rewrites its files and removes the files of resources
that no longer exist. Exporting twice with nothing changed in between writes the same bytes both
times, so `git diff` shows only real changes. Pass `--name` to label the product in `product.yaml`.

`plan` reads the tenant and prints one line per change, then writes nothing:

```
+ DeviceProfile    thermostat  create
~ Metric           thermostat/m-temp-c  update: unit
- Command          thermostat/c-old  delete (not in the bundle)
^ DeviceProfile    thermostat  publish (the draft changed)
~ Dashboard        overview  update: definition
5 change(s).
```

Each change starts with `+` (create), `~` (update), `-` (delete) or `^` (publish). The plan can also show `note:` or `blocked:`.
With no changes or blockers, `plan` prints `No changes`. Add `--fail-on-changes` to exit non-zero when
there is any change, which turns the plan into a drift check in CI.

`apply` builds the same plan, prints it, and runs it. Pass `--yes` to skip printing the plan first.
It updates resources by token. If a run fails part-way, run it again. Use `--republish` if the run
saved a rule or position change in a draft but failed to publish it.

Pass `--kinds` to limit a command to some of `device-types`, `profiles`, `integrations`,
`connectors` and `dashboards`. Without it, `export` skips the connectors with a warning on an
instance that does not run the outbound connectors area, and `plan` and `apply` read only the kinds
the bundle carries.

## What a bundle holds {#layout}

```
product.yaml                 the manifest: apiVersion, kind, an optional name
device-types/<token>.yaml
profiles/<token>.yaml        a profile with all of its definitions
integrations/<token>.yaml
connectors/<token>.yaml
dashboards/<token>.json
```

The manifest is `product.yaml`. Each resource file is named for its token and carries a `kind`.
At the top level, only the directories above and those starting with a dot are allowed.
Unknown fields, filenames that don't match their tokens and duplicate tokens cause an error.
Export sorts YAML keys and formats embedded JSON consistently. Dashboard JSON is indented
and starts with `kind` and `token`.

### Device types

```yaml
kind: DeviceType
token: thermo-v1
name: Thermo v1
profile: thermostat          # the token of the profile the type adopts
manufacturer: Acme
model: T1
maintenanceWindow: night     # a reference, see "What is not in a bundle"
metadata: {sku: T-1}
```

### Profiles

A profile file holds the profile and everything authored on it.

The hyphen in `temp-c` means you must read it through `m`.

```yaml
kind: DeviceProfile
token: thermostat
name: Thermostat
category: hvac
location: {expectedAccuracyMeters: 5.5, expectedUpdateIntervalSeconds: 60}
configurationDeclaration:
  - {key: setpoint, valueType: DOUBLE}
decoder:                      # the payload decoder document, including its test vectors
  kind: CEL
  envVersion: 1
  input: FRAME
  vectors: [...]
metrics:
  - {token: m-temp-c, key: temp-c, dataType: DOUBLE, unit: Cel, min: -40, max: 85}
calculatedMetrics:
  - {token: m-temp-f, key: temp-f, dataType: DOUBLE, expression: 'double(m["temp-c"]) * 9.0 / 5.0 + 32.0'}
commands:
  - token: c-reboot
    key: reboot
    impact: DISRUPTIVE
    parameterSchema: [{name: delay, dataType: INT}]
rules:
  - token: r-overheat
    enabled: true
    definition: {...}         # the detection rule document
    authoringGraph: {...}     # the visual canvas it was authored with, if any
```

The definition tokens (`metrics`, `calculatedMetrics`, `commands`, `rules`) are tenant-wide: a token
names one definition wherever it sits. The metric `key` is the key a measurement uses, and is unique
within the profile.

A profile may also have an `outcome` section, the limits for outcome intents. A bundle without
that section leaves the stored limits alone; `outcome: null` removes them.

To change or remove limits, [turn on `outcomeIntentsPreview.enabled`](../deployment/tuning-an-instance.md) on the
instance you apply to before you run `apply`, also with `--no-publish`. Otherwise `apply` stops at that
step, the earlier steps stay done, and the stored limits are not changed.

### Dashboards

A dashboard file is JSON. The definition is the same opaque document the console edits.

```json
{
  "kind": "Dashboard",
  "token": "overview",
  "name": "Overview",
  "definition": { "widgets": [], "layout": { "cols": 12 } }
}
```

### Connectors and integrations

```yaml
kind: Connector
token: audit-sink
type: mqtt
config: {urls: ["tcp://broker.example.com:1883"], topic: alerts, qos: 1}
credential:
  handle: env:DC_CONNECTOR_AUDIT_SINK
```

```yaml
kind: Integration
token: ttn
type: TTS_V3
enabled: true
identity: DEV_EUI
deviceTypes: [thermo-v1]
linkMetrics: true
```

## Secrets are handles {#secrets}

A bundle never contains a secret value, and that is enforced from three sides.

- The platform does not reveal a stored connector credential, only whether one is set, and it keeps
  an integration's bearer token only as a digest. An export has nothing to write.
- In place of a value, a connector names its credential by a **handle**: `env:NAME` means "the
  environment variable `NAME` when `apply` runs". `export` writes `env:DC_CONNECTOR_<TOKEN>` for a
  connector that holds a credential. Any other scheme is refused.
- Every bundle is scanned for values shaped like a secret: a value under a key such as `password`,
  `secret` or `apiKey`, a private key block, a cloud access key id, a web token, a bearer
  credential, or a URL with a password in it. `export` refuses to write, and `plan` and `apply`
  refuse to read, a bundle with a finding. The message names the file and the rule and never prints
  the value. `--allow-suspected-secrets` on `plan` and `apply` waives the scan for a value you know
  is not one.

`apply` sends a credential when a connector has none. If a change to the connector type or settings
changes who receives the credential, `apply` sends it again when the variable is set. Check the destination first.
If only the variable changed, pass `--rotate-secrets` to update every connector whose variable is set.
A missing variable blocks the plan if the connector needs a new credential.
Removing `credential` from a connector file deletes the stored credential.

An inbound integration's bearer token is generated by the server when the integration is created.
`apply` does not request it, so it is never received, printed or stored. To issue one, run
[`dcctl product rotate-integration-token <integration-token>`](../reference/dcctl.md#dcctl-product-rotate-integration-token)
(it prints only the new token on stdout, and the old one stops working at once), or rotate it in the
console.

## How apply converges {#apply}

Apply runs in dependency order: connectors, profiles with their definitions, device types,
integrations, then dashboards. Within a profile it removes definitions the bundle no longer lists,
then updates, then creates, so a key freed by a removal can be reused.

- **Drafts, then publish.** A profile, connector or dashboard is converged as a draft and then
  published. Apply publishes only when something changed, or the resource has never been published.
  For a profile it also publishes when the active version's metrics, commands, decoder or
  configuration declaration differ from the bundle. A published version cannot be read back with
  its rules or position declaration, so a rule or position change made outside `apply` does not by
  itself trigger a publish. A connector is published when its draft was written after its latest
  version, and a dashboard when its draft differs from its published version. `--no-publish`
  converges drafts and stops, and `--republish` publishes every profile, connector and dashboard in
  the bundle whether or not anything seems to have changed: use it to finish a publish that was
  skipped or failed after the draft was written. Published versions carry the label
  `dcctl product apply`.
- **Resources outside the bundle.** `plan` lists omitted resources as notes. `apply` leaves them
  in place. If you list a definition's token under a different profile, `apply` moves it even if
  you left the old profile out. In each included profile, `apply` deletes unlisted draft metrics,
  commands and rules.
- **Moves.** A definition whose token is wanted under a different profile is moved by an update, not
  deleted and recreated.
- **Things that cannot change.** An integration's type, and whether a metric is measured or
  calculated, are fixed when it is created. A bundle that disagrees with the tenant on either is a
  blocker, and `apply` refuses the whole plan before writing anything.
- **Averages over a time window (Preview).** A profile with a calculated metric that uses
  `window.avg` can be published only where the operator turned `liveAveragesPreview.enabled` on.
  Elsewhere `plan` shows a blocker and `apply` refuses before writing anything. `--no-publish` still
  saves the draft.

## Concurrent edits {#concurrency}

| Kind | Protection while applying |
| --- | --- |
| Connector | Updates and publishes are conditional on the version stamp read when the plan was made. A connector changed by someone else in between is refused with `modified by another writer`, not overwritten. |
| Dashboard | The same: updates and publishes carry the stamp. |
| Device type, profile and its definitions, integration | None. These carry no version stamp, so a concurrent edit is last-writer-wins. |

Run `plan` and `apply` close together, and re-run `plan` after a refusal.

## What is not in a bundle {#limits}

- Maintenance windows, dynamic groups, customers, geofences, assets, devices, credentials and
  notification channels are not part of a bundle. A device type's `maintenanceWindow` and a rule's
  `entityGroupToken` are references by token; the tenant you apply to must already hold them, or the
  server refuses the write.
- A dashboard's sharing with customers and groups is not carried.
- `apply` never deletes a whole device type, profile, integration, connector or dashboard.
- `export` writes drafts. A draft that was never published is exported all the same, and `apply`
  publishes it on the other side.
