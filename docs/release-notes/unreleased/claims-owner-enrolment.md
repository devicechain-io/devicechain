---
section: before-upgrade
---

## en

- **Prepare permissions for the optional database writer check.** Where the check is enabled and `dcctl` supplies the verified release image list, the chart gives device-management and command-delivery dedicated service accounts and short-lived credentials. User-management can read pods in the instance namespace and use a new ClusterRole to create Kubernetes TokenReviews. The upgrade account needs permission to create that ClusterRole and its binding. The chart creates a certificate for the internal connection and keeps it on later upgrades. If this setup fails, ordinary service can continue while the writer check remains unready.
- **Rerun claims readiness once all pods are on v2.0.** After the database migrations, a check from a v1.18 pod can report `DATABASE_GUARD_MISSING` for device-management and command-delivery during the rollout.

## es

- **Prepara los permisos para la comprobación opcional de escritura en la base de datos.** Si la comprobación está activada y `dcctl` proporciona la lista verificada de imágenes de la versión, el chart asigna a device-management y command-delivery cuentas de servicio propias y credenciales de corta duración. User-management puede leer los pods del espacio de nombres de la instancia y usar un nuevo ClusterRole para crear recursos TokenReview de Kubernetes. La cuenta que ejecuta la actualización necesita permiso para crear ese ClusterRole y su vinculación. El chart crea un certificado para la conexión interna y lo conserva en las actualizaciones posteriores. Si falla la configuración, el servicio habitual puede continuar mientras la comprobación sigue sin estar lista.
- **Repite la comprobación de preparación cuando todos los pods estén en v2.0.** Tras las migraciones de la base de datos, una comprobación desde un pod v1.18 durante el despliegue puede devolver `DATABASE_GUARD_MISSING` para device-management y command-delivery.

## zh-CN

- **为可选的数据库写入方检查准备权限。** 如果启用了检查且 `dcctl` 提供了经过验证的发布镜像列表，Chart 会为 device-management 和 command-delivery 分配专用服务账号及短期凭据。User-management 可读取实例命名空间中的 Pod，并使用新的 ClusterRole 创建 Kubernetes TokenReview。执行升级的账号需要有权创建该 ClusterRole 及其绑定。Chart 会为内部连接创建证书，并在后续升级中保留该证书。如果配置失败，普通服务可以继续运行，但写入方检查仍未就绪。
- **所有 Pod 都升级到 v2.0 后重新运行声明就绪检查。** 数据库迁移完成后，如果在滚动部署期间从 v1.18 Pod 发起检查，device-management 和 command-delivery 可能会报 `DATABASE_GUARD_MISSING`。
