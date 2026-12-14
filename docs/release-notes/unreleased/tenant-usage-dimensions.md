---
section: whats-new
---

## en

- **Registered devices and accepted commands in tenant usage.** The operator query `tenantEventUsage` can now return `registeredDevices`, the registry balance at UTC day-end including silent and disabled devices, and `commandsAccepted`, the commands admitted that UTC day. A batch counts one command per admitted device. An idempotent replay or delivery attempt adds nothing. After upgrading all serving pods, use `dcctl usage export --include-dimensions` to append both fields to CSV or JSON, after the `--include-admissions` columns when both options are used. Unavailable days appear as blank CSV fields or JSON `null`. Measured zeroes appear as `0`. The device balance requires a verified midnight snapshot, so a missed cutoff remains unavailable. Command totals start with the first fully metered day. `complete=true` still means all 24 hourly event rollups are final. Events stored after their hour was finalized are excluded. Tenant purge erases these figures along with event usage.

## es

- **Dispositivos registrados y comandos aceptados en el uso por inquilino.** La consulta de operaciones `tenantEventUsage` ahora puede devolver `registeredDevices`, el total al cierre del día UTC, que incluye los dispositivos que no envían eventos y los deshabilitados, y `commandsAccepted`, los comandos admitidos ese día UTC. Un lote cuenta un comando por dispositivo admitido. Una repetición idempotente o un intento de entrega no suma. Después de actualizar todos los pods que atienden solicitudes, usa `dcctl usage export --include-dimensions` para añadir ambos campos al CSV o JSON, después de las columnas de `--include-admissions` si se usan las dos opciones. Los días sin datos aparecen como campos vacíos en CSV o como `null` en JSON. Los ceros medidos aparecen como `0`. El total de dispositivos requiere una instantánea verificada a medianoche. Si se pierde el corte, ese día queda sin datos. Los totales de comandos empiezan el primer día medido en su totalidad. `complete=true` sigue indicando que las 24 agregaciones horarias de eventos están cerradas. Se excluyen los eventos almacenados después del cierre de su hora. La purga del inquilino borra estos datos junto con el uso de eventos.

## zh-CN

- **租户用量新增注册设备数和已接受命令数。** 运维查询 `tenantEventUsage` 现在可以返回 `registeredDevices`（UTC 日末的注册设备总数，包含未发送事件和已禁用的设备）和 `commandsAccepted`（该 UTC 日内接受的命令数）。批量请求中，每台命令获准的设备计一次。幂等重放和投递尝试不增加计数。所有提供服务的 Pod 升级后，可用 `dcctl usage export --include-dimensions` 在 CSV 或 JSON 末尾追加这两个字段；同时使用 `--include-admissions` 时，它们位于准入计数列之后。不可用的日期在 CSV 中为空，在 JSON 中为 `null`；实测为零时显示 `0`。设备数需要经验证的午夜快照，错过截止点的日期将保持不可用。命令数从首个完整计量日开始提供。`complete=true` 仍表示当天 24 个小时的事件汇总均已完成。在对应小时的汇总完成后才存储的事件不会计入。清除租户时，这些数据会与事件用量一并删除。
