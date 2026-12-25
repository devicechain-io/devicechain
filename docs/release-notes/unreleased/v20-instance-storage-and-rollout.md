---
section: before-upgrade
order: 10
---

## en

- **Move every instance to v1.18.0 and prepare Instance storage.** Every instance declared in the cluster must run the released v1.18.0, with the rollout finished, before you run v2.0 `dcctl install`. An instance on an older release goes to v1.18.0 first.
  - If the Instance CRD still uses `v1beta1` for storage, have the snapshot owner verify recovery from an off-cluster Kubernetes control-plane snapshot. Before running v1.18 `dcctl install` to switch storage to `v1`, record the snapshot in the `dc-instance-storage-snapshot` ConfigMap in the operator namespace. Set `snapshotRef` to the snapshot reference, `crdUID` to the live Instance CRD's UID, and `restoreVerified=true`.
  - After the CRD switches to `v1`, run `dcctl instances rewrite-storage --kube-context <context>` to rewrite stored objects. Rerun it if the rewrite is incomplete. If the command reports `[v1]` without valid rewrite proof, follow its instruction to restore `v1beta1` to `status.storedVersions`, then rerun it. Verify `v1` is the storage version and the only entry in `status.storedVersions`. v2.0 also checks for a completed rewrite or a record that storage started at `v1`.
  - Set `apiVersion: core.devicechain.io/v1` in your Instance manifests. The versioning policy covers Instance `v1` starting in v2.0. Kubernetes continues to serve `v1beta1` throughout v2.x and returns a deprecation warning.
  - Complete the Gateway cutover and OAuth steps below and wait for all services to finish rolling out on v1.18. For a `dcctl` upgrade, the v1.18.0 images must be the published ones, pinned by digest. Use the published images for your v2.0 `dcctl` build. The v2.0 install checks the running releases and OAuth enforcement across all declared instances.
  - The Kubernetes identity running `dcctl install` or `dcctl upgrade` needs cluster-scoped `get` on `nodes`. The commands read each relevant Pod's Node to verify the running image digest against the image index for that Node's platform.
  - Before v2.0 `dcctl install`, reconcile any DeviceChain Helm release that lacks a live Instance declaration. Install stops if any lack one.
  - Once the preparations below are complete, run v2.0 `dcctl install`, then `dcctl upgrade` for each `dcctl`-managed instance. Finish the upgrade before enabling or disabling areas. If the upgrade stalls, follow the [pending release recovery procedure](#v1170-before-upgrade) to recover forward.
  - When adding device-state to an instance, set `functionalAreas.device-state.config.projection.deviceAffinity: 'off'` in the values file for that upgrade. With affinity enabled, the upgrade refuses to add device-state if its Deployment is absent.
  - If you maintain custom NATS permissions for MQTT 5 Preview, update them before upgrading. Allow the MQTT 5 listener to publish to `$DC.<instanceId>.mqtt5-policy.v1` and device-management to subscribe to it. Deny both on the legacy shared login if it is still present. `dcctl` updates these permissions on managed brokers.
  - If an upgrade reports missing MQTT 5 Preview login Secrets, restore them from backup before retrying. If first activation stopped before writing them, restore the broker configuration from before activation, then retry.

## es

- **Lleva todas las instancias a v1.18.0 y prepara el almacenamiento de Instance.** Cada instancia declarada en el clúster debe ejecutar la versión publicada v1.18.0, con el despliegue terminado, antes de que ejecutes `dcctl install` con v2.0. Una instancia con una versión anterior pasa primero a v1.18.0.
  - Si la CRD de Instance aún usa `v1beta1` para el almacenamiento, pide al responsable de las instantáneas que verifique la restauración desde una instantánea del plano de control de Kubernetes guardada fuera del clúster. Antes de ejecutar `dcctl install` con v1.18 para cambiar el almacenamiento a `v1`, registra la instantánea en el ConfigMap `dc-instance-storage-snapshot` del espacio de nombres del operador. Indica la referencia de la instantánea en `snapshotRef`, asigna a `crdUID` el UID de la CRD de Instance activa y establece `restoreVerified=true`.
  - Cuando la CRD pase a `v1`, ejecuta `dcctl instances rewrite-storage --kube-context <context>` para reescribir los objetos almacenados. Vuelve a ejecutarlo si la reescritura sigue incompleta. Si el comando indica `[v1]` sin una prueba válida de reescritura, sigue sus instrucciones para restaurar `v1beta1` en `status.storedVersions` y vuelve a ejecutarlo. Comprueba que `v1` sea la versión de almacenamiento y la única entrada de `status.storedVersions`. v2.0 comprueba además que la reescritura haya concluido o que exista un registro de que el almacenamiento se inició en `v1`.
  - Usa `apiVersion: core.devicechain.io/v1` en tus manifiestos de Instance. La política de versiones cubre Instance `v1` a partir de v2.0. Kubernetes seguirá sirviendo `v1beta1` durante toda la serie v2.x y devolverá un aviso de obsolescencia.
  - Completa los pasos de migración a Gateway y de OAuth que se indican a continuación y espera a que todos los servicios terminen de desplegarse en v1.18. Para actualizar con `dcctl`, las imágenes de v1.18.0 deben ser las publicadas y estar fijadas por digest. Usa las imágenes publicadas para tu compilación de `dcctl` v2.0. La instalación de v2.0 comprueba qué versiones están en ejecución y que se aplique la regla de OAuth en todas las instancias declaradas.
  - La identidad de Kubernetes que ejecuta `dcctl install` o `dcctl upgrade` necesita el permiso `get` sobre `nodes` en todo el clúster. Los comandos consultan el nodo de cada pod pertinente para cotejar el resumen de la imagen en ejecución con el índice de imágenes para la plataforma de ese nodo.
  - Antes de ejecutar `dcctl install` con v2.0, reconcilia los releases de Helm de DeviceChain que carezcan de una declaración de Instance activa. La instalación se detiene si falta alguna.
  - Cuando termines los preparativos que se indican a continuación, ejecuta `dcctl install` con v2.0 y luego `dcctl upgrade` para cada instancia gestionada con `dcctl`. Completa la actualización antes de habilitar o deshabilitar áreas. Si la actualización se atasca, sigue el [procedimiento de recuperación de una actualización pendiente](#v1170-before-upgrade) para completarla.
  - Al añadir device-state a una instancia, configura `functionalAreas.device-state.config.projection.deviceAffinity: 'off'` en el archivo de valores para esa actualización. Con la afinidad activa, la actualización rechaza añadir device-state si falta su Deployment.
  - Si mantienes permisos personalizados de NATS para la versión preliminar de MQTT 5, actualízalos antes de actualizar la instancia. Permite que el receptor de MQTT 5 publique en `$DC.<instanceId>.mqtt5-policy.v1` y que device-management se suscriba. Deniega ambas operaciones a la cuenta compartida antigua si aún existe. `dcctl` actualiza estos permisos en los brokers que gestiona.
  - Si una actualización indica que faltan los Secrets de acceso de la versión preliminar de MQTT 5, restáuralos desde una copia de seguridad antes de reintentar. Si la primera activación se interrumpió antes de guardarlos, restaura la configuración del broker anterior a la activación y vuelve a intentarlo.

## zh-CN

- **将所有实例升级到 v1.18.0，并准备 Instance 存储。** 运行 v2.0 的 `dcctl install` 之前，集群中每个已声明的实例都必须运行正式发布的 v1.18.0，且部署已完成。版本更旧的实例需先升级到 v1.18.0。
  - 如果 Instance CRD 仍使用 `v1beta1` 作为存储版本，请由快照负责人验证可从集群外的 Kubernetes 控制平面快照恢复。在运行 v1.18 的 `dcctl install` 将存储切换到 `v1` 之前，在 Operator 命名空间的 `dc-instance-storage-snapshot` ConfigMap 中记录该快照。将快照引用填入 `snapshotRef`，将 `crdUID` 设为当前 Instance CRD 的 UID，并设置 `restoreVerified=true`。
  - CRD 切换到 `v1` 后，运行 `dcctl instances rewrite-storage --kube-context <context>` 重写已存储的对象。如果重写尚未完成，请重新运行该命令。如果命令报告 `[v1]` 但缺少有效的重写证明，请按提示将 `v1beta1` 恢复到 `status.storedVersions`，然后重试。确认存储版本为 `v1`，且 `status.storedVersions` 仅列出 `v1`。v2.0 还会检查重写已完成，或存在从一开始就使用 `v1` 存储的记录。
  - 在 Instance 清单中使用 `apiVersion: core.devicechain.io/v1`。从 v2.0 起，版本策略涵盖 Instance `v1`。Kubernetes 在整个 v2.x 系列中仍提供 `v1beta1`，并返回弃用警告。
  - 完成下文的 Gateway 切换和 OAuth 步骤，并等待所有服务完成 v1.18 滚动部署。使用 `dcctl` 升级时，v1.18.0 镜像必须是正式发布的镜像，并按摘要固定。请使用与你所用的 v2.0 `dcctl` 构建版本对应的发布镜像。v2.0 安装会检查所有已声明实例的运行版本和 OAuth 规则的强制执行状态。
  - 运行 `dcctl install` 或 `dcctl upgrade` 的 Kubernetes 身份需要对 `nodes` 具有集群级 `get` 权限。命令会读取相关 Pod 所在的节点，并根据镜像索引中该节点平台对应的信息验证正在运行的镜像摘要。
  - 运行 v2.0 的 `dcctl install` 前，请协调处理缺少现行 Instance 声明的 DeviceChain Helm 发行实例。任何发行实例缺少声明都会导致安装停止。
  - 完成下文的准备工作后，先运行 v2.0 的 `dcctl install`，再对每个由 `dcctl` 管理的实例运行 `dcctl upgrade`。请完成升级后再启用或停用功能领域。如果升级停滞，请按[恢复未完成升级的流程](#v1170-before-upgrade)继续升级。
  - 为实例添加 device-state 时，请在本次升级的 values 文件中设置 `functionalAreas.device-state.config.projection.deviceAffinity: 'off'`。启用亲和性时，如果缺少 device-state 的 Deployment，升级会拒绝添加该功能领域。
  - 如果为 MQTT 5 预览版维护自定义 NATS 权限，请在升级前更新权限。允许 MQTT 5 监听器向 `$DC.<instanceId>.mqtt5-policy.v1` 发布消息，并允许 device-management 订阅该主题。如果旧的共享登录账号仍存在，请禁止该账号在此主题上发布和订阅。`dcctl` 会更新其管理的消息代理上的这些权限。
  - 如果升级报告缺少 MQTT 5 预览版的登录 Secret，请从备份恢复后重试。如果首次启用在写入这些 Secret 前中断，请先恢复启用前的消息代理配置，再重试。
