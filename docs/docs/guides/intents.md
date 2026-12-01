---
title: Read and change intents
---

# Read and change intents

**Preview.** Read intents with `dcctl intent list`, `get TOKEN` and `versions TOKEN`, and change them with `create`, `edit`, `publish`, `rollback`, `suspend`, `resume` and `retire`. Intents are managed through GraphQL and `dcctl`, command line only. These commands require the automation area to be enabled. Intents observe and report what they would change and never act on devices in this release.

## Access {#access}

Sign in as a tenant member with `intent:read` to read and `intent:write` to change, using `--tenant`, `--email` and `--password`; add `--otp` when sign-in requires a second factor. Members limited to part of the tenant and service tokens are refused. Select the host with `--server` and `--tls`, or use `--instance` for its declared host and TLS setting. Server refusal messages and codes are preserved.

## Read commands {#read-commands}

`list` reads every page, newest first. Its optional `--lifecycle` accepts `DRAFT`, `SHADOW`, `ACTIVE`, `SUSPENDED` or `RETIRED`. `get` includes the draft spec and the server's draft digest. `versions` reads every page of published versions, newest first, including each spec, digest, compiler build and publisher. Use `-o table` (default) or `-o json`.

Set `PASSWORD` locally before these examples:

```bash
dcctl intent list --lifecycle SHADOW --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent get harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent versions harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

The JSON listings contain `results`, `totalRecords` and `countBasis`; `get` returns one intent object. A listing is printed only after all pages succeed. `this instance does not serve intents` means consecutive discovery samples found no automation route or no required field; the message distinguishes these cases. `still upgrading; retry` means support is mixed or unknown: wait and retry. Earlier evidence of support is kept through later old-pod answers. These conditions never become a missing token or a zero result. An actual `NOT_FOUND` refusal is preserved.

## Change commands {#change-commands}

Changing an intent requires `intent:write`. Members limited to part of the tenant, agents and service tokens are refused. `publish` and `rollback` also require `device:read`, and `suspend` is allowed with `alarm:write` instead of `intent:write`. Each command sends one change and prints the intent as the server returned it, with `-o table` (default) or `-o json`.

`create -f FILE` and `edit TOKEN -f FILE` read an intent file, in YAML or JSON:

```yaml
apiVersion: automation.devicechain.io/v1alpha1
kind: Intent
metadata:
  token: harbor-mode
  name: Harbor mode
  description: Quay lamps hold eco mode
spec:
  target:
    groupToken: quay-lamps
    groupVersion: 3
  point:
    configKey: mode
  value:
    valueType: STRING
    value: eco
  class: OPTIMIZATION
  ceiling:
    maxDevices: 100
  reconcile:
    minIntervalSeconds: 300
    maxLinesPerReconcile: 50
    maxActuationsPerDevicePerDay: 4
```

The file is read strictly. An unknown key, a missing key, a duplicate key, a second document, another `apiVersion` or `kind`, or a spec the platform refuses is rejected before anything is sent. `create` makes a `DRAFT` intent owned by you. `edit` replaces the draft spec only: it reads the intent and names the draft digest it read, so if the draft changed in between, the server answers `CONFLICT`. The command prints that and does not try again; read the intent again and decide. A file whose token, name or description differs from the intent's is rejected.

`publish TOKEN` publishes the draft as a new version and puts the intent in `SHADOW`. Add `--draft-digest` with the digest printed by `get`, `create` or `edit` to publish exactly the draft you read; without it the command reads the intent and publishes the draft held at that moment. `rollback TOKEN --version N` publishes an earlier version again, as the next version. `suspend TOKEN` stops a `SHADOW` intent and records an optional `--note`, `resume TOKEN` returns it to `SHADOW`, and `retire TOKEN` ends it for good: there is no delete, and a retired token is never reused in the tenant.

```bash
dcctl intent create -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent edit harbor-mode -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent publish harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent rollback harbor-mode --version 1 --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent suspend harbor-mode --note "maintenance window" --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent resume harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent retire harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

A refusal is printed with the server's code and message, unchanged, and nothing is retried: for example `CONFLICT`, `INVALID_SPEC`, `NOT_IN_STATE`, `OVERLAPPING_INTENT`, `QUOTA_EXCEEDED` or `BOUNDARY_NOT_HELD`. `publish` and `rollback` are refused `DEPENDENCY_UNAVAILABLE` whenever the instance cannot check the intent's target; nothing is published in that case.

## What the numbers mean {#what-the-numbers-mean}

The **desired record** is the configuration DeviceChain holds for each device, not what the device has reported. A future `drifted: 0` means that record matches the intent; it does not prove devices applied it. These read commands do not serve device drift counts. Their listing totals count intent or version records, and version numbers and epoch identify revisions. Tables with totals end with `Counts are from the desired record, not from device reports.` JSON listings carry `"countBasis": "desired-record"` at the top level.

See the [command reference](../reference/dcctl.md#dcctl-intent) and [Preview policy](../deployment/versioning-policy.md#compatibility-surfaces).
