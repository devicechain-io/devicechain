---
section: before-upgrade
---

## en

- **Optional writer inventory.** If you enable `claimReadinessCensus` with a verified release catalogue, the user-management census account is also granted read access to nodes, to node leases in the `kube-node-lease` namespace and to the `dc-nats` StatefulSet in the instance namespace. The identity that runs the upgrade must be allowed to create a Role and RoleBinding in `kube-node-lease`. New command-delivery replicas must verify their container and node with user-management before serving. This check needs Kubernetes 1.30 or newer: on an older cluster, `dcctl` refuses the upgrade before it changes anything while `claimReadinessCensus.enabled` is true, so set it to false first. Use the instance’s `dc-nats` service on port 4222. The broker system login gains read access to route, gateway and leaf connection reports. Enforcement stays off.

## es

- **Inventario opcional de escritores.** Si activas `claimReadinessCensus` con un catálogo de imágenes verificadas, la cuenta de inventario de user-management también recibe acceso de lectura a los nodos, a los leases de los nodos en el espacio de nombres `kube-node-lease` y al StatefulSet `dc-nats` del espacio de nombres de la instancia. La identidad que ejecuta la actualización necesita permiso para crear un Role y un RoleBinding en `kube-node-lease`. Las nuevas réplicas de command-delivery deben verificar el contenedor y el nodo con user-management antes de atender solicitudes. Esta comprobación requiere Kubernetes 1.30 o posterior: en un clúster anterior, `dcctl` rechaza la actualización antes de cambiar nada mientras `claimReadinessCensus.enabled` sea true, así que configúralo primero en false. Usa el servicio `dc-nats` de la instancia en el puerto 4222. La cuenta de sistema del bróker obtiene acceso de lectura a los informes de rutas, puertas de enlace y conexiones de nodos hoja. La aplicación de las reglas sigue desactivada.

## zh-CN

- **可选的写入者清单。** 如果启用 `claimReadinessCensus` 并使用已验证的发行镜像清单，user-management 的清点账户还将获得节点、`kube-node-lease` 命名空间中的节点 Lease 以及实例命名空间中 `dc-nats` StatefulSet 的读取权限。执行升级的身份需要有权在 `kube-node-lease` 中创建 Role 和 RoleBinding。新的 command-delivery 副本必须先通过 user-management 验证自身容器和节点，才能提供服务。此检查需要 Kubernetes 1.30 或更高版本：在更早版本的集群上，只要 `claimReadinessCensus.enabled` 为 true，`dcctl` 就会在进行任何更改之前拒绝升级，因此请先将其设为 false。请使用实例的 `dc-nats` 服务和端口 4222。消息代理的系统账户将获得路由、网关和叶节点连接报告的读取权限。强制执行仍处于关闭状态。
