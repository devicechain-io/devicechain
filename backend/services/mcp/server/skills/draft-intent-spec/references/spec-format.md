# The intent file

`dcctl intent preview`, `create` and `edit` read this file, as YAML or JSON. It borrows the layout of a Kubernetes manifest but is not a Kubernetes resource. It is read strictly: an unknown, missing or duplicate key, a second document, or another `apiVersion` or `kind` is refused before anything is sent.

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

## Fields

| Field | What it holds |
| --- | --- |
| `metadata.token` | The intent's token, unique in the tenant for good. |
| `metadata.name`, `metadata.description` | Text for people. The description is optional. |
| `spec.target.groupToken` | A dynamic device group. |
| `spec.target.groupVersion` | A published version of that group, at least 1. The group's members are frozen at that version. |
| `spec.point.configKey` | The configuration key the devices should hold, at most 128 characters. |
| `spec.value.valueType` | `STRING`, `LONG`, `DOUBLE`, `BOOLEAN` or `JSON`: the type the devices' profiles declare for the key. |
| `spec.value.value` | The value, as text, at most 1,024 bytes. |
| `spec.class` | `SCHEDULE` or `OPTIMIZATION`. |
| `spec.ceiling.maxDevices` | The most devices the target may hold. This release accepts up to 10,000. |
| `spec.reconcile.minIntervalSeconds` | The shortest time between evaluations, from 60 to 86,400 seconds. |
| `spec.reconcile.maxLinesPerReconcile` | The most devices one bulk change may carry, from 1 to 10,000. |
| `spec.reconcile.maxActuationsPerDevicePerDay` | The most times a day one device may be changed, from 1 to 1,440. |

When the person has no preference for the reconcile fields, suggest the values in the example above and say they are suggestions.

## The value is exact

The value is compared as written, so it must be spelled the way device-management stores a value of that type. A spelling the platform would rewrite is refused `INVALID_SPEC` when the person previews or creates the file. If you are not sure of the spelling, say so.

## What the platform checks, and when

- `dcctl intent preview` reports the target's devices by how their profiles declare the key, and whether publishing would be refused about the target, the declarations or an overlap. It stores nothing.
- Creating is refused when the tenant already holds 50 intents that are not retired. Publishing also checks the tenant's quota of observed devices, which a preview does not read.
- A target larger than the ceiling is refused `CEILING_EXCEEDED`; a group of more than 10,000 devices is refused `TARGET_REJECTED` with `TARGET_TOO_LARGE`.
- Two live intents may not hold the same key with the same class for a device in common: `OVERLAPPING_INTENT`.
