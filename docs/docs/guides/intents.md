---
title: Read intents
---

# Read intents

**Preview.** Read intents with `dcctl intent list`, `get TOKEN` and `versions TOKEN`. Intents are managed through GraphQL and `dcctl`, command line only. These commands read existing intents; they require the automation area to be enabled. Intents observe and report what they would change and never act on devices in this release.

## Access {#access}

Sign in as a tenant member with `intent:read`, using `--tenant`, `--email` and `--password`; add `--otp` when sign-in requires a second factor. Members limited to part of the tenant and service tokens are refused. Select the host with `--server` and `--tls`, or use `--instance` for its declared host and TLS setting. Server refusal messages and codes are preserved.

## Read commands {#read-commands}

`list` reads every page, newest first. Its optional `--lifecycle` accepts `DRAFT`, `SHADOW`, `ACTIVE`, `SUSPENDED` or `RETIRED`. `get` includes the draft spec and the server's draft digest. `versions` reads every page of published versions, newest first, including each spec, digest, compiler build and publisher. Use `-o table` (default) or `-o json`.

Set `PASSWORD` locally before these examples:

```bash
dcctl intent list --lifecycle SHADOW --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent get harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent versions harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

The JSON listings contain `results`, `totalRecords` and `countBasis`; `get` returns one intent object. A listing is printed only after all pages succeed. `this instance does not serve intents` means consecutive discovery samples found no automation route or no required field; the message distinguishes these cases. `still upgrading; retry` means support is mixed or unknown: wait and retry. Earlier evidence of support is kept through later old-pod answers. These conditions never become a missing token or a zero result. An actual `NOT_FOUND` refusal is preserved.

## What the numbers mean {#what-the-numbers-mean}

The **desired record** is the configuration DeviceChain holds for each device, not what the device has reported. A future `drifted: 0` means that record matches the intent; it does not prove devices applied it. These read commands do not serve device drift counts. Their listing totals count intent or version records, and version numbers and epoch identify revisions. Tables with totals end with `Counts are from the desired record, not from device reports.` JSON listings carry `"countBasis": "desired-record"` at the top level.

## Author and publish through GraphQL {#author-and-publish}

Intents are written against the automation area's GraphQL endpoint, `/api/automation/graphql`, as a signed-in person: every mutation is refused to an agent or a service token (`AGENT_NOT_PERMITTED`) and to a member limited to part of the tenant. `createIntent` needs `intent:write`; `publishIntent` and `rollbackIntent` also need `device:read`. The spec is one JSON document passed as a string. This one asks the devices of version 3 of the published dynamic group `quay-lamps` to hold the configuration value `dim` = `40`:

```json
{
  "target": { "groupToken": "quay-lamps", "groupVersion": 3 },
  "point": { "configKey": "dim" },
  "value": { "valueType": "LONG", "value": "40" },
  "class": "SCHEDULE",
  "ceiling": { "maxDevices": 2000 },
  "reconcile": {
    "minIntervalSeconds": 60,
    "maxLinesPerReconcile": 500,
    "maxActuationsPerDevicePerDay": 4
  }
}
```

```graphql
mutation Create($request: IntentCreateRequest!) {
  createIntent(request: $request) { token lifecycle draftDigest }
}

mutation Publish($token: String!, $digest: String!) {
  publishIntent(token: $token, draftDigest: $digest) { token lifecycle publishedVersion }
}
```

Pass the spec document as the string `request.spec`, together with `token`, `name` and an optional `description`. `createIntent` returns a `DRAFT`; its `draftDigest` is what `publishIntent` must name, so a draft changed since you read it is refused with `CONFLICT` instead of being published unseen. Change a draft with `replaceIntentDraft`, naming the digest you last read in `expectedDraftDigest`. The value text is exact: write it the way device-management stores that value, since it is compared as written. `target.groupVersion` names a published version of the group, and the group's membership is frozen at that version.

Publishing makes a new version and puts the intent in `SHADOW`. Publishing the same spec again changes nothing. `rollbackIntent` publishes an earlier version again as the next version, from `SHADOW` only. `suspendIntent` (also allowed with `alarm:write`), `resumeIntent` and `retireIntent` move the lifecycle; a retired intent's token is never reused. Read the result back with `dcctl intent get`, as described above.

## Overlaps {#overlaps}

Two live intents may not hold the same configuration key on the same class for a device in common. `publishIntent` asks device-management, and refuses `OVERLAPPING_INTENT` when another live intent on the same key and class shares a device with the target; the refusal names the other intent in its `otherIntentToken` extension. Resolve it by narrowing one group, choosing another key or class, or retiring the other intent, then publish again. `CANDIDATE_TARGET_REJECTED` means whether the two overlap could not be decided because one target was rejected; the other intent or its group has to change first, and retrying does not help.

## Troubleshooting {#troubleshooting}

| Refusal | Meaning and what to do |
| --- | --- |
| `INVALID_SPEC` | The spec does not parse or validate: an unknown or duplicate key, a missing field, a number that is not an integer, or a value over a limit. Compare it with the limits `automationInfo` reports. |
| `CONFLICT` | The draft changed since you read it, another publish in the tenant holds the slot, or the token was ever used. Re-read the intent and retry. |
| `NOT_IN_STATE` | The operation is not allowed from the intent's lifecycle, for example `rollbackIntent` on a `DRAFT`. |
| `TARGET_REJECTED`, `KEY_UNDECLARED`, `DECLARED_TYPE_MISMATCH`, `CEILING_EXCEEDED` | The target cannot be observed: the group or version is not usable, no member's profile declares the key, none declares it with the intended value's type, or the group has more members than `ceiling.maxDevices`. |
| `QUOTA_EXCEEDED` | The tenant is at its limit of intents that are not retired, or of devices its intents observe together; the `quota` extension names which. |
| `DEPENDENCY_UNAVAILABLE` | device-management gave no usable answer, or the publish deadline passed. Nothing was written. During an upgrade, publish again once it has finished. |
| `BOUNDARY_NOT_HELD` | The area cannot show that the message broker refuses an anonymous client. Every mutation except `suspendIntent` and `retireIntent` is refused until it can. |
| `AGENT_NOT_PERMITTED` | An agent or a service token tried to change an intent. Sign in as a person. |

An intent that reaches `SHADOW` is not acting on devices in this release, and `lifecycle` never becomes `ACTIVE`.


See the [command reference](../reference/dcctl.md#dcctl-intent) and [Preview policy](../deployment/versioning-policy.md#compatibility-surfaces).
