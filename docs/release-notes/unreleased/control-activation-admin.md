---
section: whats-new
---

## en

- **Device control readiness and reports.** Control enforcement is off throughout v2.0. Administrators can query tenant readiness and its blockers with `tenantControlAdmissionReadiness` in the admin GraphQL API. Requests to enable enforcement remain blocked and report why. In the device-management API, the read-only `controlAdmission` check reports which device changes or commands would be refused.
  - Placing a hold records it immediately. The pending-hold API adds `pendingControlHold`, `cancelPendingControlHold` and optional `placeControlHold.requestId`, but there are no pending holds. Recorded holds do not block device changes or pause command submission or delivery, during or after the upgrade.
  - Device configuration changes and command submissions can leave evidence of what the rules would have refused. The upgrade also adds storage for control requests and their results. It creates no signing key for activation records.
  - The optional database writer check is off by default. When enabled, it probes device-management and command-delivery pods and reports `LIVE_OLD_WRITER` for the older write protocol. It rules out a pod from another service only if the pod is ready and every container uses a verified release image with its original entrypoint. Unknown images and unverified containers still count as possible writers. `dcctl` supplies the verified list when deploying its own release images. Local builds, custom registries or tags, and upgrades retaining older image pins omit the list. A change to the list rolls user-management.

## es

- **Comprobación de preparación e informes de control de dispositivos.** La aplicación de las reglas de control está desactivada en v2.0. Los administradores pueden consultar la preparación de un entorno y los motivos que la impiden con `tenantControlAdmissionReadiness` en la API GraphQL de administración. Las solicitudes para activar las reglas se bloquean e indican el motivo. En la API de gestión de dispositivos, la consulta de solo lectura `controlAdmission` indica qué cambios o comandos se rechazarían.
  - Una restricción se registra de inmediato. La API añade `pendingControlHold`, `cancelPendingControlHold` y el campo opcional `placeControlHold.requestId`, pero no hay restricciones pendientes. Las restricciones registradas no bloquean cambios en dispositivos ni pausan el envío o la entrega de comandos durante ni después de la actualización.
  - Los cambios de configuración y los envíos de comandos pueden dejar constancia de lo que habrían rechazado las reglas. La actualización también añade almacenamiento para las solicitudes de control y sus resultados. No crea ninguna clave de firma para los registros de activación.
  - La comprobación opcional de escritura en la base de datos está desactivada por defecto. Si se activa, verifica los pods de device-management y command-delivery e indica `LIVE_OLD_WRITER` si usan el protocolo de escritura anterior. Solo descarta un pod de otro servicio si está listo y cada contenedor usa una imagen verificada de la versión con su punto de entrada original. Las imágenes desconocidas y los contenedores sin verificar siguen contando como posibles escritores. `dcctl` proporciona la lista verificada cuando despliega las imágenes de su propia versión. Las compilaciones locales, los registros o etiquetas personalizados y las actualizaciones que conservan referencias a imágenes antiguas omiten la lista. Un cambio en la lista provoca un nuevo despliegue de user-management.

## zh-CN

- **设备控制就绪检查和报告。** v2.0 始终关闭控制规则的强制执行。管理员可通过管理 GraphQL API 的 `tenantControlAdmissionReadiness` 查询租户是否就绪及阻碍就绪的原因。启用强制执行的请求仍会被阻止，并返回原因。在设备管理 API 中，只读的 `controlAdmission` 检查会报告哪些设备变更或命令会被拒绝。
  - 设置控制保持时会立即记录。待处理控制保持 API 新增 `pendingControlHold`、`cancelPendingControlHold` 和可选的 `placeControlHold.requestId`，但没有待处理的控制保持记录。升级期间和升级后，已记录的控制保持不会阻止设备变更，也不会暂停命令提交或交付。
  - 设备配置变更和命令提交可留下规则原本会拒绝什么的记录。升级还为控制请求及其结果增加了存储空间，不会创建用于激活记录的签名密钥。
  - 可选的数据库写入方检查默认关闭。启用后，它会检查 device-management 和 command-delivery 的 Pod，发现旧版写入协议时报告 `LIVE_OLD_WRITER`。只有其他服务的 Pod 已就绪，且其中每个容器都运行已验证的发布镜像和原始入口点时，才会将其排除。未知镜像和未经验证的容器仍视为可能的写入方。`dcctl` 部署自身版本的发布镜像时会提供已验证的镜像列表。本地构建、自定义镜像仓库或标签，以及保留旧版镜像固定值的升级均不提供该列表。列表改变会触发 user-management 滚动部署。
