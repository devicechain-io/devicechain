---
title: Control holds
---

# Control holds

**Preview.** A control hold is a person's recorded claim on a device, or on a published version of a dynamic device group: *this person holds these points, for this reason, until this time*. Holds are served from v1.11 on the device-management GraphQL API and may change in a minor release.

:::warning A hold records. It refuses nothing in this release.

No attribute write, command, bulk change or schedule is stopped, delayed, cancelled or re-routed because a hold exists. Every claim answers `enforced: false`, and no setting, tier or flag turns enforcement on. Do not rely on a hold to protect equipment or people: it is a supervisory record, not an interlock, and it never replaces a physical lockout.

:::

Use holds in this release to record who has taken supervisory control of what and why, and to get the holds, roles and procedures in place before a later release starts acting on them.

## Access {#access}

Every hold operation requires the `control:hold` authority. It is not part of any built-in role; the tenant administrator's `*` satisfies it, and a custom role may grant it.

- Only a **person signed in directly** places, renews or releases a hold. An agent, a service account and a service are refused `INVALID_VALUE`, even when their token carries the authority.
- A member whose access is limited to part of the tenant (a customer, a group) holds, reads, renews and releases only the holds inside that part. A device or a hold outside it reads exactly as one that does not exist.
- Releasing follows access, not who placed the hold: anyone with `control:hold` who can see a hold may renew or release it. The record keeps who placed it and who released it.

Grant `control:hold` to custom roles only after the upgrade to v1.11 has finished rolling out, and remove the grants before going back to an earlier release; see [roles](../user-guide/members-roles-and-customer-users.md).

## Place a hold {#place}

A hold names a scope, the points it covers, a reason and an expiry.

```graphql
# schema: device-management
mutation {
  placeControlHold(request: {
    scope: { kind: DEVICE, token: "pump-17" }
    points: [{ kind: ALL }]
    reason: "Impeller replacement, work order 4411"
    expiresAt: "2027-03-01T16:00:00Z"
  }) {
    token
    enforced
    holder
    expiresAt
    latestExpiry
  }
}
```

- **Scope.** `DEVICE` with the device token, or `GROUP_VERSION` with the group token and a published `version` of a dynamic group of devices. No other kind can be held. A scope that names nothing is refused `REFERENCE_VIOLATION`.
- **Points.** `ALL` alone, or between one and sixty-four `KEY` points, each with the key it names.
- **Reason.** Required, at most 1024 bytes.
- **Expiry.** In the future and at most seven days from placement. A tenant has at most one thousand live holds; one more is refused `LIMIT_EXCEEDED`.

A hold on a group version keeps that version's membership resolved while the hold is unreleased. It does not stop the group from being deleted.

## Renew and release {#renew-release}

`renewControlHold(token, expiresAt)` moves a live hold's expiry, earlier or later, never past `latestExpiry` (seven days from placement). A hold that has lapsed or was released cannot be renewed: place a new one.

`releaseControlHold(token)` ends a hold now. Releasing a released hold changes nothing and returns it.

A hold whose expiry passes stops being live at that moment. It is marked with `releaseReason: EXPIRED` shortly afterwards, usually within a minute; until then it still has no `releasedAt`, so judge liveness by `expiresAt`, or list with `liveOnly: true`.

## Read holds {#read}

```graphql
# schema: device-management
query {
  controlClaims(criteria: { pageNumber: 1, pageSize: 50, liveOnly: true }) {
    results {
      token
      enforced
      holder
      reason
      scope { kind deviceToken groupToken groupVersion }
      points { kind key }
      expiresAt
    }
    pagination { totalRecords }
  }
}
```

`controlClaims` lists claims newest first and can be narrowed to one `scope`; `controlClaim(token)` reads one, released or not, and answers null for a token that names nothing you can see. Claims are never deleted. `acquiredGeneration` and `releasedGeneration` are decimal strings: they are 64-bit counters that order a tenant's claim changes.
