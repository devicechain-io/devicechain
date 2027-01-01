---
section: before-upgrade
order: 1
---

## en

- **Back up both databases, the root key escrow and your values file.** If your instance runs a version older than v2.1.0, follow the [upgrade path to v2.1.0](#v210-before-upgrade) first. With the v2.2 `dcctl`, run [`dcctl install` once per cluster](#rolling-upgrades) with its original settings. Then run `dcctl upgrade` for each instance.
- **Wait until every pod runs v2.2 before enabling any new Preview.** Keep your existing settings in the [values file](./tuning-an-instance.md#changing) when you run `dcctl upgrade --values`.
- **[3D zones](./tuning-an-instance.md#tunable).** Wait until every pod runs v2.2 and all recovery tools support 3D zones. Then enable `zones3dPreview.enabled` in a separate upgrade.
- **[Configuration through an edge gateway](./tuning-an-instance.md#tunable).** Upgrade the participating edge agents to v2.2. Check that each broker storing a replica has 128 MiB free (16 MiB with `--compact`). Enable `gatewayConfigPreview.enabled` in a separate upgrade. Then set `childConfiguration` on the agents and restart them.
- **[Time-window averages](../user-guide/calculated-metrics.md#time-window-averages).** Allow up to 1 GiB of extra disk space on the message broker. Enable `liveAveragesPreview.enabled` in a separate upgrade.
- **[Outcome intents](./automation-area.md#enable).** Enable the automation area if needed. Wait for all automation and device-management pods to run v2.2. Enable `intentExecutionPreview.enabled` first, then `outcomeIntentsPreview.enabled` in a separate upgrade. Each tenant must [allow review](../guides/intents.md#intent-promotion-review). This release allows trials and reviews only.
- **[Automation packages](../user-guide/setting-up-a-solution.md#import).** Once the rollout finishes, set `automationPackagesPreview.enabled` to `true`.

## es

- **Haz una copia de seguridad de las dos bases de datos, del archivo de custodia de la clave raíz y de tu archivo de valores.** Si tu instancia es anterior a v2.1.0, sigue primero los [pasos para llegar a v2.1.0](#v210-before-upgrade). Con el `dcctl` de v2.2, ejecuta [`dcctl install` una vez por clúster](#rolling-upgrades) con los ajustes originales. Después ejecuta `dcctl upgrade` para cada instancia.
- **Espera a que todos los pods ejecuten v2.2 antes de activar cualquier función nueva en vista previa.** Conserva los ajustes que ya tienes en el [archivo de valores](./tuning-an-instance.md#changing) cuando ejecutes `dcctl upgrade --values`.
- **[Zonas 3D](./tuning-an-instance.md#tunable).** Espera a que todos los pods ejecuten v2.2 y todas las herramientas de recuperación admitan zonas 3D. Después activa `zones3dPreview.enabled` en una actualización aparte.
- **[Configuración a través de una pasarela](./tuning-an-instance.md#tunable).** Actualiza a v2.2 los agentes de borde que participen. Comprueba que cada servidor del broker que guarde una réplica tenga 128 MiB libres (16 MiB con `--compact`). Activa `gatewayConfigPreview.enabled` en una actualización aparte. Después configura `childConfiguration` en los agentes y reinícialos.
- **[Promedios por intervalo](../user-guide/calculated-metrics.md#time-window-averages).** Reserva hasta 1 GiB adicional en el disco del broker de mensajes. Activa `liveAveragesPreview.enabled` en una actualización aparte.
- **[Intenciones de resultado](./automation-area.md#enable).** Activa el área de automatización si hace falta. Espera a que todos los pods de automation y device-management ejecuten v2.2. Activa primero `intentExecutionPreview.enabled` y luego `outcomeIntentsPreview.enabled` en otra actualización. Cada inquilino debe [permitir la revisión](../guides/intents.md#intent-promotion-review). En esta versión solo puedes probar y revisar estas intenciones.
- **[Paquetes de automatización](../user-guide/setting-up-a-solution.md#import).** Cuando termine el despliegue, pon `automationPackagesPreview.enabled` en `true`.

## zh-CN

- **先备份两个数据库、根密钥托管文件和你的 values 文件。** 如果实例版本低于 v2.1.0，请先按[升级步骤升到 v2.1.0](#v210-before-upgrade)。使用 v2.2 的 `dcctl`，按原安装设置[为每个集群运行一次 `dcctl install`](#rolling-upgrades)。然后为每个实例运行 `dcctl upgrade`。
- **等所有 Pod 都运行 v2.2 后，再启用新的预览功能。** 运行 `dcctl upgrade --values` 时，请在 [values 文件](./tuning-an-instance.md#changing)中保留已有设置。
- **[三维区域](./tuning-an-instance.md#tunable)。** 请等到所有 Pod 都运行 v2.2，且所有恢复工具都支持三维区域。然后单独升级一次，启用 `zones3dPreview.enabled`。
- **[通过网关下发配置](./tuning-an-instance.md#tunable)。** 将所有参与的边缘代理升级到 v2.2。确认消息代理上每个流副本有 128 MiB 可用空间（使用 `--compact` 时为 16 MiB）。单独升级一次以启用 `gatewayConfigPreview.enabled`。然后在边缘代理上设置 `childConfiguration` 并重启这些代理。
- **[计算指标的时间窗口平均值](../user-guide/calculated-metrics.md#time-window-averages)。** 为消息代理额外预留最多 1 GiB 的磁盘空间。单独升级一次以启用 `liveAveragesPreview.enabled`。
- **[结果意图](./automation-area.md#enable)。** 如果尚未启用自动化区域，请先启用。等所有 automation 和 device-management Pod 都运行 v2.2 后，先启用 `intentExecutionPreview.enabled`，再单独升级一次以启用 `outcomeIntentsPreview.enabled`。每个租户还需[允许审核](../guides/intents.md#intent-promotion-review)。本版本仅支持试运行和审核。
- **[自动化包](../user-guide/setting-up-a-solution.md#import)。** 滚动升级完成后，将 `automationPackagesPreview.enabled` 设为 `true`。
