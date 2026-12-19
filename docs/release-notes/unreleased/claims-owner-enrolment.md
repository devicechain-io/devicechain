---
section: before-upgrade
---

## en

- **Claim readiness.** With the optional census enabled and a release catalogue present, the chart gives device-management and command-delivery separate service accounts and projected credentials. It also lets user-management get pods in the instance namespace and, through a new ClusterRole, create Kubernetes TokenReviews. The installer needs permission to create that ClusterRole and its binding. Enrolment failures do not interrupt service or enable enforcement.

## es

- **Preparación de reclamaciones.** Con el censo opcional habilitado y un catálogo de versión disponible, el chart asigna cuentas de servicio y credenciales proyectadas separadas a device-management y command-delivery. También permite que user-management consulte pods en el espacio de nombres de la instancia y, mediante un nuevo ClusterRole, cree TokenReviews de Kubernetes. El instalador necesita permisos para crear ese ClusterRole y su asociación. Los fallos de registro no interrumpen el servicio ni activan la aplicación de las reglas.

## zh-CN

- **声明就绪检查。** 启用可选的清查功能且存在版本目录时，Helm 图表会为 device-management 和 command-delivery 分别配置服务账号和投射凭据。它还允许 user-management 在实例命名空间中获取 Pod，并通过新的 ClusterRole 创建 Kubernetes TokenReview。安装程序需要有权创建该 ClusterRole 及其绑定。注册失败不会中断服务，也不会启用强制执行。
