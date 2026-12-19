---
section: before-upgrade
---

## en

- **Permissions for the database write check.** The check is off by default. Where it is on and `dcctl` supplies the release image list, the chart gives device-management and command-delivery their own service accounts and short-lived credentials. user-management may then read pods in the instance namespace and, through a new ClusterRole, create Kubernetes TokenReviews. Whoever runs the upgrade needs permission to create that ClusterRole and its binding. The chart makes a certificate for this internal connection and keeps it on later upgrades. A failure here does not interrupt service.

## es

- **Permisos para la comprobación de escrituras en la base de datos.** La comprobación está desactivada de forma predeterminada. Cuando está activada y `dcctl` facilita la lista de imágenes de la versión, el chart asigna a device-management y command-delivery cuentas de servicio propias y credenciales de corta duración. user-management puede entonces leer los pods del espacio de nombres de la instancia y, mediante un nuevo ClusterRole, crear TokenReviews de Kubernetes. Quien ejecute la actualización necesita permiso para crear ese ClusterRole y su asociación. El chart genera un certificado para esta conexión interna y lo conserva en las actualizaciones posteriores. Un fallo en este proceso no interrumpe el servicio.

## zh-CN

- **数据库写入检查所需的权限。** 此项检查默认关闭。启用检查且 `dcctl` 提供发布镜像清单时，Helm 图表会为 device-management 和 command-delivery 分别配置独立的服务账号和短期凭据。user-management 随后可以读取实例命名空间中的 Pod，并通过新的 ClusterRole 创建 Kubernetes TokenReview。执行升级的账号需要有权创建该 ClusterRole 及其绑定。图表会为这条内部连接生成证书，并在后续升级中保留该证书。此过程失败不会中断服务。
