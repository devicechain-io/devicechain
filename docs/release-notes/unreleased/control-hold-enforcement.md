---
section: whats-new
---

## en

- **Control holds can refuse (Preview).** A platform operator can switch one tenant at a time from `SHADOW` to `ENFORCE`. There, a live hold refuses the shared configuration writes and commands it covers with `CONTROL_HOLD`, except a person's own direct action. No tenant is switched by the upgrade. Only commands over MQTT 3.1.1 are covered, so HTTP command pull, desired configuration, MQTT 5 connections and firmware updates are closed for a tenant while it enforces. Only tenants created on v2.0 with the writer census on can be switched. See [Enforce control holds](../guides/enforcing-control-holds.md).

## es

- **Las retenciones de control pueden rechazar (vista previa).** Un operador de la plataforma puede cambiar los inquilinos de `SHADOW` a `ENFORCE`, uno por uno. En ese modo, una retención activa rechaza con `CONTROL_HOLD` las escrituras de configuración compartida y los comandos que cubre, salvo la acción directa de una persona. La actualización no cambia ningún inquilino. Solo se cubren los comandos por MQTT 3.1.1, por lo que la recogida de comandos por HTTP, la configuración deseada, las conexiones MQTT 5 y las actualizaciones de firmware quedan cerradas para un inquilino mientras aplica las retenciones. Solo se pueden cambiar los inquilinos creados en la v2.0 con el censo de escritores activado. Consulta [Aplicar las retenciones de control](../guides/enforcing-control-holds.md).

## zh-CN

- **控制保持可以拒绝操作（预览）。** 平台运维人员可以逐个把租户从 `SHADOW` 切换到 `ENFORCE`。在该模式下，有效的保持会以 `CONTROL_HOLD` 拒绝它所覆盖的共享配置写入和命令，人员自己直接发起的操作除外。升级不会切换任何租户。只有通过 MQTT 3.1.1 发送的命令受到覆盖，因此租户强制执行期间，HTTP 命令拉取、期望配置、MQTT 5 连接和固件更新都会关闭。只有在 v2.0 上、写入者普查已开启时创建的租户才能切换。参见[强制执行控制保持](../guides/enforcing-control-holds.md)。
