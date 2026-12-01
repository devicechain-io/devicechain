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

## Preview a document {#preview-a-document}

The GraphQL query `previewIntent` takes an intent document and answers what its target holds now: how many devices it has, those devices by the value type their profile declares for the key, and how many hold a value. Devices whose profile does not declare the key are counted in the row whose `declaredValueType` is null. It is served through GraphQL only, stores nothing, and needs `intent:write` and `device:read` together; agents, service tokens and members limited to part of the tenant are refused.

Its `eligibility` is `ELIGIBLE` or the refusal code publishing would give about the target, the declarations or an overlap with another intent. Eligible does not mean the document will be published: the answer is a snapshot, and publishing also checks the tenant's observed-devices quota, which a preview does not read, so it may still be refused. One preview runs per tenant at a time; a second is refused `CONFLICT` and can be retried. Every count in the answer is from the desired record.

## What the numbers mean {#what-the-numbers-mean}

The **desired record** is the configuration DeviceChain holds for each device, not what the device has reported. A future `drifted: 0` means that record matches the intent; it does not prove devices applied it. These read commands do not serve device drift counts. Their listing totals count intent or version records, and version numbers and epoch identify revisions. Tables with totals end with `Counts are from the desired record, not from device reports.` JSON listings carry `"countBasis": "desired-record"` at the top level.

See the [command reference](../reference/dcctl.md#dcctl-intent) and [Preview policy](../deployment/versioning-policy.md#compatibility-surfaces).
