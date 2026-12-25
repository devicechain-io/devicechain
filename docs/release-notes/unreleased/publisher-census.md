---
section: before-upgrade
order: 61
---

## en

- **Prepare the writer census only if you plan to enforce control holds.** It is off by default. Turn it on with `claimReadinessCensus.enabled: true` in a `--values` file, before you create the tenants that should enforce later.
  - It needs Kubernetes 1.30 or newer and the release images that `dcctl` installs. The account that runs `dcctl` must be able to manage a Role and RoleBinding in `kube-node-lease`, read the `dc-<instance.id>-owner-tls` Secret in the instance namespace, and create a ClusterRole and ClusterRoleBinding for TokenReviews.
  - Leave `DC_OWNER_DM_ACCOUNT`, `DC_OWNER_CD_ACCOUNT` and `DC_OWNER_POD_NAME` out of `extraEnv`. If the chart creates the shared service account, choose a `serviceAccount.name` that differs from the dedicated accounts. The chart refuses these conflicts.
  - When you turn the census off again, run the upgrade without `--skip-infrastructure`, which removes the extra grants.

## es

- **Prepara el censo de escritores solo si piensas aplicar las retenciones de control.** Está desactivado por defecto. Actívalo con `claimReadinessCensus.enabled: true` en un archivo de `--values`, antes de crear los inquilinos que deban aplicarlas más adelante.
  - Requiere Kubernetes 1.30 o posterior y las imágenes de la versión que instala `dcctl`. La cuenta que ejecuta `dcctl` debe poder gestionar un Role y un RoleBinding en `kube-node-lease`, leer el Secret `dc-<instance.id>-owner-tls` en el espacio de nombres de la instancia y crear un ClusterRole y un ClusterRoleBinding para TokenReview.
  - Omite `DC_OWNER_DM_ACCOUNT`, `DC_OWNER_CD_ACCOUNT` y `DC_OWNER_POD_NAME` de `extraEnv`. Si el chart crea la cuenta de servicio compartida, elige un `serviceAccount.name` distinto del de las cuentas dedicadas. El chart rechaza esos conflictos.
  - Cuando vuelvas a desactivar el censo, ejecuta la actualización sin `--skip-infrastructure` para retirar los permisos adicionales.

## zh-CN

- **仅当你打算强制执行控制保持时，才需要准备写入者普查。** 它默认关闭。请在创建以后需要强制执行的租户之前，在 `--values` 文件中设置 `claimReadinessCensus.enabled: true` 来开启它。
  - 它需要 Kubernetes 1.30 或更高版本，以及由 `dcctl` 安装的正式发布镜像。运行 `dcctl` 的账号必须能够管理 `kube-node-lease` 中的 Role 和 RoleBinding，读取实例命名空间中的 `dc-<instance.id>-owner-tls` Secret，并创建用于 TokenReview 的 ClusterRole 和 ClusterRoleBinding。
  - 不要在 `extraEnv` 中设置 `DC_OWNER_DM_ACCOUNT`、`DC_OWNER_CD_ACCOUNT` 和 `DC_OWNER_POD_NAME`。如果由 Chart 创建共享服务账号，请将 `serviceAccount.name` 设为不同于专用服务账号的名称。Chart 会拒绝这些冲突配置。
  - 再次关闭普查时，请在升级命令中省略 `--skip-infrastructure`，以便撤销额外的权限。
