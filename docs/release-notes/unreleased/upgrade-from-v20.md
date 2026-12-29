---
section: before-upgrade
order: 1
---

## en

- **Upgrade from v2.0.0 with v2.1's own `dcctl`.** Back up both databases, the root key escrow and your values file first. Then run `dcctl install` once for the cluster and `dcctl upgrade` for each instance, with the settings the cluster was installed with. This upgrade is rolling: it does not need the planned pause of the upgrade to v2.0. An instance on v1.18 must first move to v2.0.0; `dcctl` refuses to skip it. See [Rolling upgrades](#rolling-upgrades).
- **Use the new features when every pod runs v2.1.** Preview settings, staged and scheduled firmware rollouts, commands through a gateway and agent policies for bulk changes all need the new version everywhere. The entries below say what an older pod does with each.

## es

- **Actualiza desde v2.0.0 con el `dcctl` de v2.1.** Primero haz una copia de seguridad de las dos bases de datos, de la custodia de la clave raíz y de tu archivo de valores. Después ejecuta `dcctl install` una vez para el clúster y `dcctl upgrade` para cada instancia, con los ajustes con los que se instaló el clúster. Esta actualización es progresiva: no necesita la pausa planificada de la actualización a v2.0. Una instancia en v1.18 debe pasar primero a v2.0.0; `dcctl` se niega a saltarla. Consulta [Actualizaciones progresivas](#rolling-upgrades).
- **Usa las funciones nuevas cuando todos los pods ejecuten v2.1.** Los ajustes en vista previa, los despliegues de firmware por etapas o programados, los comandos a través de una pasarela y las políticas de agentes para cambios masivos necesitan la versión nueva en todas partes. Las entradas siguientes indican qué hace un pod anterior con cada una.

## zh-CN

- **使用 v2.1 自带的 `dcctl` 从 v2.0.0 升级。** 请先备份两个数据库、根密钥托管文件和 values 文件。然后为集群运行一次 `dcctl install`，再为每个实例运行 `dcctl upgrade`，并使用安装集群时的设置。此次升级为滚动升级，不需要升级到 v2.0 时的计划停机。运行 v1.18 的实例必须先升级到 v2.0.0；`dcctl` 会拒绝跳过该版本。参见[滚动升级](#rolling-upgrades)。
- **请在所有 Pod 都运行 v2.1 之后再使用新功能。** 预览设置、分阶段或按计划的固件推出、经由网关的命令，以及针对批量变更的代理策略，都要求所有 Pod 运行新版本。下面的条目说明旧版 Pod 对每项功能的处理方式。
