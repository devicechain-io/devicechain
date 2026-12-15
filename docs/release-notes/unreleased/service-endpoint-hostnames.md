---
section: before-upgrade
---

## en

- **Service endpoint hostnames.** Before upgrading, replace any infrastructure service hostname that contains only whitespace with the correct hostname. Such a value now counts as a missing endpoint, so a service that needs that peer fails closed: it can refuse to start or leave the dependent feature disabled. This includes LwM2M and Sparkplug ingestion.

## es

- **Nombres de host de los servicios.** Antes de actualizar, sustituya cualquier nombre de host de un servicio de infraestructura que contenga solo espacios en blanco por el nombre correcto. Ese valor ahora se considera un punto de conexión ausente, de modo que un servicio que necesita ese par falla de forma segura: puede negarse a iniciarse o dejar desactivada la función que depende de él. Esto incluye la ingesta de LwM2M y de Sparkplug.

## zh-CN

- **服务端点主机名。** 升级前，请将任何仅包含空白字符的基础设施服务主机名替换为正确的主机名。此类值现在会被视为缺失的端点，依赖该对端的服务会以关闭失败的方式处理：可能拒绝启动，或使相关功能保持禁用。其中包括 LwM2M 和 Sparkplug 数据接入。
