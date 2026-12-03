---
section: whats-new
---

## en

- **Fleet state summaries (Preview).** `fleetStateSummary` and `dcctl bulk-change state` count the
  devices of a fleet target snapshot or a device group by device type or by configuration sync:
  `IN_SYNC`, `PENDING`, `REJECTED`, `NEVER_REPORTED` or `NOT_CONFIGURED`. Configuration sync
  compares each device's report with the revision currently desired of it, so a device that
  applied an older revision counts as `PENDING`. Values beyond the bucket limit are added up in
  `otherCount` rather than dropped, and a scoped member is counted only the devices it can read.
  See [Fleet state summaries](../reference/graphql-api.md#fleet-state-summaries).

## es

- **Resúmenes de estado de flota (Preview).** `fleetStateSummary` y `dcctl bulk-change state`
  cuentan los dispositivos de una instantánea de destino de flota o de un grupo de dispositivos por
  tipo de dispositivo o por sincronización de configuración: `IN_SYNC`, `PENDING`, `REJECTED`,
  `NEVER_REPORTED` o `NOT_CONFIGURED`. La sincronización de configuración compara la notificación
  de cada dispositivo con la revisión deseada actualmente para él, de modo que un dispositivo que
  aplicó una revisión anterior cuenta como `PENDING`. Los valores que superan el límite de grupos
  se suman en `otherCount` en lugar de descartarse, y a un miembro con ámbito limitado solo se le
  cuentan los dispositivos que puede leer. Consulta
  [Resúmenes de estado de flota](../reference/graphql-api.md#fleet-state-summaries).

## zh-CN

- **设备群状态汇总（Preview）。** `fleetStateSummary` 和 `dcctl bulk-change state` 按设备类型或按配置同步状态
  （`IN_SYNC`、`PENDING`、`REJECTED`、`NEVER_REPORTED` 或 `NOT_CONFIGURED`）统计设备群目标快照或设备组中的设备。
  配置同步状态把每台设备的上报与当前对它期望的修订进行比较，因此已应用较旧修订的设备计为 `PENDING`。
  超出分组上限的值会合计到 `otherCount` 而不是被丢弃，对具有受限范围的成员只统计它可以读取的设备。
  参见[设备群状态汇总](../reference/graphql-api.md#fleet-state-summaries)。
