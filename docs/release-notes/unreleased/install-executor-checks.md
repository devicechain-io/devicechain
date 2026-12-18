---
section: before-upgrade
---

## en

- **Pause executor requests before `dcctl install`.** Install now checks the whole cluster for unfinished operations and target-held infrastructure state. Grant the installer permission to list InstanceOperations and read `dc-k8s-system/dcctl-infra-custody`. If an executor API is unavailable, grant `get` on its CustomResourceDefinition so dcctl can verify that it is absent. If the API version or executor protocol is newer, use a matching dcctl even for older requests. Custody records with binary data also stop maintenance.

## es

- **Pause las solicitudes del ejecutor antes de ejecutar `dcctl install`.** La instalación ahora comprueba en todo el clúster si hay operaciones pendientes o si el destino controla el estado de la infraestructura. Conceda a quien realiza la instalación permiso para listar los recursos InstanceOperation y leer `dc-k8s-system/dcctl-infra-custody`. Si una API del ejecutor no está disponible, conceda el permiso `get` sobre su CustomResourceDefinition para que dcctl pueda verificar que no existe. Si la versión de la API o el protocolo del ejecutor es más reciente, use la versión correspondiente de dcctl incluso para solicitudes antiguas. Los registros de custodia con datos binarios también detienen el mantenimiento.

## zh-CN

- **运行 `dcctl install` 前请暂停提交执行器请求。** 安装时会检查整个集群是否有未完成的操作或由目标端托管的基础设施状态。请授予安装人员列出 InstanceOperation 资源和读取 `dc-k8s-system/dcctl-infra-custody` 的权限。若执行器 API 不可用，请授予对相应 CustomResourceDefinition 的 `get` 权限，以便 dcctl 确认该定义不存在。若 API 版本或执行器协议较新，即使处理旧请求也请使用匹配的 dcctl 版本。托管记录中含有二进制数据时，维护操作也会停止。
