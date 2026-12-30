---
section: before-upgrade
---

## en

- **Console assistant Preview.** Leave `assistantAllowedDestinations` unset until every ai-inference pod has upgraded. This optional list defaults to empty and reserves CIDR exceptions for assistant model connections only. The service validates the list at startup.

## es

- **Vista previa del asistente de la consola.** Omita `assistantAllowedDestinations` hasta que se hayan actualizado todos los pods de ai-inference. Esta lista opcional está vacía por defecto y reserva excepciones CIDR solo para las conexiones del asistente a los modelos. El servicio valida la lista al arrancar.

## zh-CN

- **控制台助手预览版。** 请在所有 ai-inference Pod 升级完毕后再设置 `assistantAllowedDestinations`。此可选列表默认为空，仅为助手连接模型预留 CIDR 例外。服务启动时会校验该列表。
