---
section: before-upgrade
---

## en

- **LONG attribute values must be exact.** Setting a `LONG` attribute, importing a `LONG` facet value or creating a configuration bulk change with a `LONG` value now refuses a value that is a whole number only after rounding, such as `9007199254740993.0` (stored before as `9007199254740992`), `1e-400` (stored as `0`) or `-9223372036854775809` (stored as `-9223372036854775808`). Exact spellings are accepted and stored as before, including `3.0` and `1e3`; values already stored are unchanged, and bulk changes created before the upgrade still replay. While old and new pods overlap during the rolling upgrade, a write served by an old pod can still be rounded; a value rounded before the upgrade cannot be recovered and must be written again.

## es

- **Los valores de atributo LONG deben ser exactos.** Establecer un atributo `LONG`, importar un valor de faceta `LONG` o crear un cambio masivo de configuración con un valor `LONG` ahora rechaza un valor que solo es un número entero después de redondearlo, como `9007199254740993.0` (antes se almacenaba como `9007199254740992`), `1e-400` (se almacenaba como `0`) o `-9223372036854775809` (se almacenaba como `-9223372036854775808`). Las escrituras exactas se aceptan y se almacenan como antes, incluidas `3.0` y `1e3`; los valores ya almacenados no cambian y los cambios masivos creados antes de la actualización se siguen pudiendo repetir. Mientras los pods antiguos y nuevos coexisten durante la actualización gradual, una escritura atendida por un pod antiguo todavía puede redondearse; un valor redondeado antes de la actualización no se puede recuperar y debe escribirse de nuevo.

## zh-CN

- **LONG 属性值必须精确。** 设置 `LONG` 属性、导入 `LONG` 分面值或以 `LONG` 值创建配置批量变更时，现在会拒绝只有经过舍入才成为整数的值，例如 `9007199254740993.0`（此前存储为 `9007199254740992`）、`1e-400`（存储为 `0`）或 `-9223372036854775809`（存储为 `-9223372036854775808`）。精确的写法照常接受并按原样存储，包括 `3.0` 和 `1e3`；已存储的值不变，升级前创建的批量变更仍可重放。在滚动升级期间新旧 Pod 并存时，由旧 Pod 处理的写入仍可能被舍入；升级前已被舍入的值无法恢复，需要重新写入。
