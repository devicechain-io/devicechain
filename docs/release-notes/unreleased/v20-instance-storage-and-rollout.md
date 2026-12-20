---
section: before-upgrade
order: 10
---

## en

- **Prepare Instance storage and finish the approved v1.18 rollout.** Use the approved v1.18 release on every declared instance in the cluster before running v2.0 `dcctl install`.
  - If the Instance CRD still uses `v1beta1` for storage, have the snapshot owner verify recovery from an off-cluster Kubernetes control-plane snapshot. Before running v1.18 `dcctl install` to switch storage to `v1`, record the snapshot in the `dc-instance-storage-snapshot` ConfigMap in the operator namespace. Set `snapshotRef` to the snapshot reference, `crdUID` to the live Instance CRD's UID, and `restoreVerified=true`.
  - After the CRD switches to `v1`, run `dcctl instances rewrite-storage --kube-context <context>` to rewrite stored objects. Run the same command if the CRD already uses `v1` and the rewrite is incomplete. Verify `v1` is the storage version and the only entry in `status.storedVersions`. v2.0 also checks for a completed rewrite or a record that storage started at `v1`.
  - Set `apiVersion: core.devicechain.io/v1` in your Instance manifests. The versioning policy covers Instance `v1` starting in v2.0. Kubernetes continues to serve `v1beta1` throughout v2.x and returns a deprecation warning.
  - Complete the Gateway cutover and OAuth steps below and wait for all services to finish rolling out on v1.18. For a `dcctl` upgrade, use the approved v1.18 image digests and the published images for your v2.0 `dcctl` build. The v2.0 install checks the running releases and OAuth enforcement across all declared instances.
  - Once the preparations below are complete, run v2.0 `dcctl install`, then `dcctl upgrade` for each `dcctl`-managed instance. Finish the upgrade before enabling or disabling areas. Instances originally installed with Helm follow the [existing Helm installation procedure](#chart-only-upgrade). If the upgrade stalls, follow the [pending release recovery procedure](#v1170-before-upgrade) to recover forward. For a direct Helm upgrade, leave `--atomic` off.

## es

- **Prepara el almacenamiento de Instance y completa el despliegue de la versión v1.18 aprobada.** Usa la versión v1.18 aprobada en cada instancia declarada del clúster antes de ejecutar `dcctl install` con v2.0.
  - Si la CRD de Instance aún usa `v1beta1` para el almacenamiento, pide al responsable de las instantáneas que verifique la restauración desde una instantánea del plano de control de Kubernetes guardada fuera del clúster. Antes de ejecutar `dcctl install` con v1.18 para cambiar el almacenamiento a `v1`, registra la instantánea en el ConfigMap `dc-instance-storage-snapshot` del espacio de nombres del operador. Indica la referencia de la instantánea en `snapshotRef`, asigna a `crdUID` el UID de la CRD de Instance activa y establece `restoreVerified=true`.
  - Cuando la CRD pase a `v1`, ejecuta `dcctl instances rewrite-storage --kube-context <context>` para reescribir los objetos almacenados. Ejecuta el mismo comando si la CRD ya usa `v1` y la reescritura sigue incompleta. Comprueba que `v1` sea la versión de almacenamiento y la única entrada de `status.storedVersions`. v2.0 comprueba además que la reescritura haya concluido o que exista un registro de que el almacenamiento se inició en `v1`.
  - Usa `apiVersion: core.devicechain.io/v1` en tus manifiestos de Instance. La política de versiones cubre Instance `v1` a partir de v2.0. Kubernetes seguirá sirviendo `v1beta1` durante toda la serie v2.x y devolverá un aviso de obsolescencia.
  - Completa los pasos de migración a Gateway y de OAuth que se indican a continuación y espera a que todos los servicios terminen de desplegarse en v1.18. Para actualizar con `dcctl`, usa los digests aprobados de las imágenes de v1.18 y las imágenes publicadas para tu compilación de `dcctl` v2.0. La instalación de v2.0 comprueba qué versiones están en ejecución y que se aplique la regla de OAuth en todas las instancias declaradas.
  - Cuando termines los preparativos que se indican a continuación, ejecuta `dcctl install` con v2.0 y luego `dcctl upgrade` para cada instancia gestionada con `dcctl`. Completa la actualización antes de habilitar o deshabilitar áreas. Si la instancia se instaló originalmente con Helm, sigue el [procedimiento para instalaciones existentes de Helm](#chart-only-upgrade). Si la actualización se atasca, sigue el [procedimiento de recuperación de una actualización pendiente](#v1170-before-upgrade) para completarla. Si actualizas directamente con Helm, deja `--atomic` desactivado.

## zh-CN

- **准备 Instance 存储并完成获准的 v1.18 滚动部署。** 运行 v2.0 的 `dcctl install` 之前，集群中每个已声明的实例都应使用获准的 v1.18 版本。
  - 如果 Instance CRD 仍使用 `v1beta1` 作为存储版本，请由快照负责人验证可从集群外的 Kubernetes 控制平面快照恢复。在运行 v1.18 的 `dcctl install` 将存储切换到 `v1` 之前，在 Operator 命名空间的 `dc-instance-storage-snapshot` ConfigMap 中记录该快照。将快照引用填入 `snapshotRef`，将 `crdUID` 设为当前 Instance CRD 的 UID，并设置 `restoreVerified=true`。
  - CRD 切换到 `v1` 后，运行 `dcctl instances rewrite-storage --kube-context <context>` 重写已存储的对象。如果 CRD 已使用 `v1` 但尚未完成重写，也请运行同一命令。确认存储版本为 `v1`，且 `status.storedVersions` 仅列出 `v1`。v2.0 还会检查重写已完成，或存在从一开始就使用 `v1` 存储的记录。
  - 在 Instance 清单中使用 `apiVersion: core.devicechain.io/v1`。从 v2.0 起，版本策略涵盖 Instance `v1`。Kubernetes 在整个 v2.x 系列中仍提供 `v1beta1`，并返回弃用警告。
  - 完成下文的 Gateway 切换和 OAuth 步骤，并等待所有服务完成 v1.18 滚动部署。使用 `dcctl` 升级时，请使用获准的 v1.18 镜像摘要，以及与你所用的 v2.0 `dcctl` 构建版本对应的发布镜像。v2.0 安装会检查所有已声明实例的运行版本和 OAuth 规则的强制执行状态。
  - 完成下文的准备工作后，先运行 v2.0 的 `dcctl install`，再对每个由 `dcctl` 管理的实例运行 `dcctl upgrade`。请完成升级后再启用或停用功能领域。最初通过 Helm 安装的实例应遵循[现有 Helm 安装的升级流程](#chart-only-upgrade)。如果升级停滞，请按[恢复未完成升级的流程](#v1170-before-upgrade)继续升级。如果直接使用 Helm 升级，请保持 `--atomic` 关闭。
