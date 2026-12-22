---
section: whats-new
---

## en

- **Provider image verification.** Grant the identity running `dcctl` cluster-wide `get` permission on `nodes`. When a runtime reports a child digest from the release index, `dcctl` checks it against the pod’s node OS and architecture. This covers the provider, the issuer and the console init container. Providers installed with Helm on v1.18 continue to use `helm upgrade`.

## es

- **Verificación de imágenes del proveedor.** Concede a la identidad que ejecuta `dcctl` el permiso `get` sobre `nodes` en todo el clúster. Cuando el entorno de ejecución informa del digest de una imagen hija del índice de la versión, `dcctl` comprueba que coincida con el sistema operativo y la arquitectura del nodo del pod. Esto incluye al proveedor, al emisor y al contenedor de inicio de la consola. Para los proveedores instalados con Helm en v1.18, sigue usando `helm upgrade`.

## zh-CN

- **提供方镜像验证。** 为运行 `dcctl` 的身份授予集群范围内对 `nodes` 的 `get` 权限。当容器运行时报告发行版镜像索引中的子镜像摘要时，`dcctl` 会检查它是否与 Pod 所在节点的操作系统和架构匹配。此检查涵盖提供方、签发方和控制台的初始化容器。在 v1.18 中通过 Helm 安装的提供方仍使用 `helm upgrade` 升级。
