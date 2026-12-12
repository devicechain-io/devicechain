---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **`dcctl upgrade` refuses a Helm release left pending, before it changes anything.** If an earlier run stopped while Helm was applying the instance's release (`pending-upgrade`, `pending-install` or `pending-rollback`), the upgrade now refuses at the start and names the remedy: make sure no other run is applying it, roll it back with `helm rollback`, then rerun. Previously Helm refused only at the release submit, after the upgrade had already rewritten credentials and infrastructure.
- **`dcctl upgrade` replans when the declaration's overlay, shard groups or front-end choice changed under it.** An upgrade that finds the values overlay, shard groups, development egress allowance, front-end choice or envelope record changed since it planned now stops before writing anything and asks you to rerun it, as it already did for the image and the MQTT and proxy settings.
- **The cluster lock is checked at more points during an upgrade.** It is checked before the Helm release is submitted, before each retry of a declaration annotation write, and once the database admission lock is acquired.
- **`dcctl instances reclaim` takes the lock only from the holder you confirmed.** If the lock changed hands after you typed the holder back, the reclaim refuses and asks you to run it again. If the reclaimed lock cannot be released afterwards, the command now reports an error instead of printing that the lock is free.

## es

- **`dcctl upgrade` rechaza una versión de Helm que quedó pendiente antes de cambiar nada.** Si una ejecución anterior se detuvo mientras Helm aplicaba la versión de la instancia (`pending-upgrade`, `pending-install` o `pending-rollback`), la actualización ahora se niega al comenzar e indica la solución: asegúrese de que ninguna otra ejecución la esté aplicando, revierta la versión con `helm rollback` y vuelva a ejecutarla. Antes, Helm solo la rechazaba al enviar la versión, cuando la actualización ya había reescrito credenciales e infraestructura.
- **`dcctl upgrade` vuelve a planificar cuando la superposición de valores, los grupos de fragmentos o la elección de front-end de la declaración cambiaron mientras tanto.** Una actualización que detecta cambios desde su planificación en la superposición de valores, los grupos de fragmentos, la autorización de salida de desarrollo, la elección de front-end o el registro de sobres ahora se detiene antes de escribir nada y le pide que la vuelva a ejecutar, como ya hacía con la imagen y con los ajustes de MQTT y de proxy.
- **El bloqueo del clúster se comprueba en más puntos durante una actualización.** Se comprueba antes de enviar la versión de Helm, antes de cada reintento de escritura de una anotación de la declaración y en cuanto se obtiene el bloqueo de admisión de la base de datos.
- **`dcctl instances reclaim` solo toma el bloqueo del titular que usted confirmó.** Si el bloqueo cambió de titular después de que usted escribiera el titular, la recuperación se niega y le pide que la vuelva a ejecutar. Si después no se puede liberar el bloqueo recuperado, el comando ahora informa de un error en lugar de indicar que el bloqueo está libre.

## zh-CN

- **`dcctl upgrade` 会在做出任何更改之前拒绝处于挂起状态的 Helm 发布。** 如果之前的某次运行在 Helm 应用实例发布期间中止（`pending-upgrade`、`pending-install` 或 `pending-rollback`），升级现在会在开始时拒绝执行并给出修复方法：确认没有其他运行正在应用该发布，使用 `helm rollback` 回滚，然后重新运行。此前，Helm 只会在提交发布时拒绝，而那时升级已经改写了凭据和基础设施。
- **当声明的值覆盖、分片组或前端选择在升级期间发生变化时，`dcctl upgrade` 会重新规划。** 如果升级发现值覆盖、分片组、开发出站许可、前端选择或信封记录自规划以来已更改，现在会在写入任何内容之前停止，并提示你重新运行，与此前对镜像以及 MQTT 和代理设置的处理方式相同。
- **升级期间会在更多环节检查集群锁。** 在提交 Helm 发布之前、每次重试声明注解写入之前，以及获取数据库准入锁之后，都会检查集群锁。
- **`dcctl instances reclaim` 只从你确认的持有者手中接管锁。** 如果在你输入持有者之后锁已转到其他持有者手中，回收会拒绝执行并提示你重新运行。如果回收的锁随后无法释放，该命令现在会报告错误，而不是显示锁已释放。
