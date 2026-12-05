# Reading intent plans and shadow reports

## What the record is

- An intent declares one configuration value that the devices of a published group version should hold. While it is in `SHADOW`, the platform evaluates it every `reconcile.minIntervalSeconds` or more slowly, and records a **plan** whenever what it observed differs from the last evaluation. Nothing is sent to a device and no bulk change is created.
- Every device count is from the **desired record**: the configuration DeviceChain holds for each device. It says nothing about whether a device applied that configuration. A `driftedCount` of 0 means the record matches the intent, not that the devices do.
- A null count was not read: the target was refused, the ceiling was exceeded, or there was no earlier evaluation to compare with. Report it as unknown, never as zero.
- Plans are kept for 90 days, and at most the newest 5,000 per intent, apart from the one the intent's status rests on. A window reaching further back counts only the plans kept.

## Versions and epochs

- `version` is the published version that was evaluated. A rollback publishes an earlier spec again as a new version.
- `epoch` changes at every publish, rollback, suspend and resume. The plans of one epoch describe one published version between two lifecycle changes. Only plans of the intent's current `epoch` describe it now.
- `shadow` is true on every plan in this release: no intent acts.

## Plan fields

| Field | Meaning |
| --- | --- |
| `memberCount` | Devices in the target group version. |
| `inSyncCount` | Devices that already hold the intended value. |
| `driftedCount` | Devices that do not hold it and could take it. |
| `keyUndeclaredCount` | Devices whose profile does not declare the configuration key. They cannot take the value. |
| `declaredTypeMismatchCount` | Devices whose profile declares the key with another value type. |
| `plannedLines` | Devices the next bulk change would carry, had the intent acted. |
| `joinedCount`, `leftCount` | Devices that entered or left the target since the previous evaluation. |
| `backlogReconciles` | Bulk changes it would take to set every drifted device at the intent's own limits. |
| `ceilingExceeded` | The target held more devices than the intent's ceiling; no device was read. |
| `targetRejectedCode` | Why device-management refused the target, when it did. |
| `bulkChangeReady` | Whether a bulk change could have started in the tenant; null when not known. |

## Target refusal codes

| Code | Meaning |
| --- | --- |
| `GROUP_NOT_FOUND` | The target group does not exist. |
| `GROUP_NOT_A_DEVICE_GROUP` | The target group is not a device group. |
| `GROUP_NOT_VERSIONED` | The group has no published versions. |
| `GROUP_VERSION_NOT_FOUND` | The spec names a group version that does not exist. |
| `PROFILE_VERSION_MISSING` | A member's profile names an active version that does not exist. An operator investigates; it is never a member that declares nothing. |
| `TARGET_TOO_LARGE` | The group is larger than one intent may hold in this release (10,000 devices). |

## Would-be status codes

The report's `refusals` and `statusTimes` use the intent's would-be status: `SATISFIED`, `CONVERGING`, `PARTIAL` or `BLOCKED`, with a code when there is one.

| Code | Meaning |
| --- | --- |
| `DEPENDENCY_UNAVAILABLE` | Device-management gave no usable answer; the evaluation is tried again later. |
| `OBSERVATION_UNSTABLE` | The target kept changing while it was being read, several evaluations in a row. |
| `NOT_ACTIVATED` | Device-management answered that a bulk change could not start in the tenant now. Evaluation goes on; an operator checks the tenant's bulk-change readiness. |
| `CEILING_EXCEEDED` | The target holds more devices than the intent's ceiling. |
| `OWNER_NOT_QUALIFIED` | The intent's owner could not run the bulk change it would create. |
| `OWNER_STANDING_UNKNOWN` | Whether the owner could run it was not known. |
| `EMPTY_TARGET` | The target holds no devices. |
| `KEY_UNDECLARED` | Some members' profiles do not declare the key. |
| `DECLARED_TYPE_MISMATCH` | Some members' profiles declare the key with another value type. |
| `TARGET_REJECTED:` followed by a code | Device-management refused the target with that code (table above). |

`ownerStandingChanges` counts each change of the owner's standing, to `OWNER_QUALIFIES`, `OWNER_NOT_QUALIFIED` or `OWNER_STANDING_UNKNOWN`.

`shadowDwellSeconds` is how long the intent has been in `SHADOW` without a break; null when it is not in `SHADOW`.

## What a person can do about each finding

Say what the finding suggests; the person decides and acts.

- A refused target, a group version that no longer fits, or a ceiling exceeded: the person edits the draft and publishes a new version, or retires the intent.
- Devices whose profile does not declare the key, or declares another type: the person fixes the device profiles or narrows the group.
- An owner who does not qualify: the owner's own permissions decide this; the person reviews who owns the intent.
- A target that keeps changing, or a dependency that is unavailable: wait and read again; if it persists, an operator checks device-management.
