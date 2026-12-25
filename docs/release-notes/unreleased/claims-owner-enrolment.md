---
section: before-upgrade
---

## en

- **Prepare permissions for the optional database writer check.** Where the check is enabled and `dcctl` supplies the verified release image list, the chart gives device-management and command-delivery dedicated service accounts and short-lived credentials. User-management can list pods in the instance namespace. With the verified image list, the census account can also get individual pods and create Kubernetes TokenReviews. The upgrade account must be able to read the `dc-<instance.id>-owner-tls` Secret in the instance namespace and create the TokenReview ClusterRole and ClusterRoleBinding. If setup fails, ordinary service can continue while the writer check remains unready.
- **Check chart overrides before enabling the census.** Leave `DC_OWNER_DM_ACCOUNT`, `DC_OWNER_CD_ACCOUNT` and `DC_OWNER_POD_NAME` out of `extraEnv` for the participating services. If the chart creates the shared service account, choose a `serviceAccount.name` distinct from the dedicated accounts. The chart refuses those conflicts.
- **Internal certificate and CA.** On upgrade, the chart reuses the complete pair until rotation is due. It replaces missing or incomplete material.
- **Rerun claims readiness once all pods are on v2.0.** After the database migrations, a check from a v1.18 pod can report `DATABASE_GUARD_MISSING` for device-management and command-delivery during the rollout.

## es

- **Prepara los permisos para la comprobación opcional de escritores de la base de datos.** Si la comprobación está activada y `dcctl` proporciona la lista verificada de imágenes de la versión, el chart asigna a device-management y command-delivery cuentas de servicio propias y credenciales de corta duración. User-management puede enumerar los pods del espacio de nombres de la instancia. Con la lista de imágenes verificadas, la cuenta del censo también puede consultar pods individuales y crear recursos TokenReview de Kubernetes. La cuenta que ejecuta la actualización debe poder leer el Secret `dc-<instance.id>-owner-tls` en el espacio de nombres de la instancia y crear el ClusterRole y el ClusterRoleBinding de TokenReview. Si falla la configuración, el servicio habitual puede continuar mientras la comprobación sigue sin estar lista.
- **Revisa los valores del chart antes de habilitar el censo.** Omite `DC_OWNER_DM_ACCOUNT`, `DC_OWNER_CD_ACCOUNT` y `DC_OWNER_POD_NAME` de `extraEnv` en los servicios participantes. Si el chart crea la cuenta de servicio compartida, elige un `serviceAccount.name` distinto del de las cuentas dedicadas. El chart rechaza esos conflictos.
- **Certificado y CA internos.** Al actualizar, el chart reutiliza el par completo hasta que toca renovarlo. Si falta algún elemento o está incompleto, lo reemplaza.
- **Repite la comprobación de preparación cuando todos los pods estén en v2.0.** Tras las migraciones de la base de datos, una comprobación desde un pod v1.18 durante el despliegue puede devolver `DATABASE_GUARD_MISSING` para device-management y command-delivery.

## zh-CN

- **为可选的数据库写入方检查准备权限。** 如果启用了检查且 `dcctl` 提供了经过验证的发布镜像列表，Chart 会为 device-management 和 command-delivery 分配专用服务账号及短期凭据。User-management 可以列出实例命名空间中的 Pod。有经过验证的镜像列表时，普查账号还可以获取单个 Pod，并创建 Kubernetes TokenReview。执行升级的账号必须能读取实例命名空间中的 `dc-<instance.id>-owner-tls` Secret，并创建用于 TokenReview 的 ClusterRole 和 ClusterRoleBinding。如果配置失败，普通服务可以继续运行，但写入方检查仍未就绪。
- **启用普查前检查 Chart 覆盖项。** 在参与普查的服务的 `extraEnv` 中省略 `DC_OWNER_DM_ACCOUNT`、`DC_OWNER_CD_ACCOUNT` 和 `DC_OWNER_POD_NAME`。如果由 Chart 创建共享服务账号，请将 `serviceAccount.name` 设为不同于专用服务账号的名称。Chart 会拒绝这些冲突配置。
- **内部证书和 CA。** 升级时，Chart 会保留完整的证书和 CA，直到需要轮换。材料缺失或不完整时，Chart 会重新生成。
- **所有 Pod 都升级到 v2.0 后重新运行声明就绪检查。** 数据库迁移完成后，如果在滚动部署期间从 v1.18 Pod 发起检查，device-management 和 command-delivery 可能会报 `DATABASE_GUARD_MISSING`。
