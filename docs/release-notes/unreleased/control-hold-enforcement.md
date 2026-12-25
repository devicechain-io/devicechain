---
section: whats-new
order: 110
---

## en

- **Control holds can refuse (Preview).** A platform operator can switch one tenant at a time from `SHADOW` to `ENFORCE`. There, a live hold refuses the shared configuration writes and commands it covers with `CONTROL_HOLD`, except a person's own direct action. No tenant is switched by the upgrade: in `SHADOW` a hold is recorded at once and blocks nothing. See [Enforce control holds](../guides/enforcing-control-holds.md).
  - Only tenants created on v2.0 with the writer census on can be switched. The tenants you upgrade from v1.18 stay in `SHADOW`.
  - Only commands over MQTT 3.1.1 are covered, so HTTP command pull, desired configuration, MQTT 5 connections and firmware updates are closed for a tenant while it enforces.
  - The admin API requests enforcement, aborts a request, and returns a tenant to `SHADOW` after an operator has confirmed the holds that end with it. `tenantControlAdmissionReadiness` names what blocks a tenant.
  - If a command delivery process stopped while it was sending, enforcement stays blocked for every tenant. `blockedCommandPublishers` lists such processes. Once you have made sure that such a process is stopped for good, `assumeCommandPublisherSends` records that its commands may have been delivered. They are never sent again and end with an unknown outcome.

## es

- **Las retenciones de control pueden rechazar (vista previa).** Un operador de la plataforma puede cambiar los inquilinos de `SHADOW` a `ENFORCE`, uno por uno. En ese modo, una retención activa rechaza con `CONTROL_HOLD` las escrituras de configuración compartida y los comandos que cubre, salvo la acción directa de una persona. La actualización no cambia ningún inquilino: en `SHADOW`, una retención se registra de inmediato y no bloquea nada. Consulta [Aplicar las retenciones de control](../guides/enforcing-control-holds.md).
  - Solo se pueden cambiar los inquilinos creados en la v2.0 con el censo de escritores activado. Los que actualizas desde v1.18 permanecen en `SHADOW`.
  - Solo se cubren los comandos por MQTT 3.1.1, por lo que la recogida de comandos por HTTP, la configuración deseada, las conexiones MQTT 5 y las actualizaciones de firmware quedan cerradas para un inquilino mientras aplica las retenciones.
  - La API de administración solicita la aplicación, cancela una solicitud y devuelve un inquilino a `SHADOW` después de que un operador confirme las retenciones que dejan de tener efecto. `tenantControlAdmissionReadiness` indica qué impide el cambio de un inquilino.
  - Si un proceso de entrega de comandos se detuvo mientras enviaba, la aplicación queda bloqueada para todos los inquilinos. `blockedCommandPublishers` muestra esos procesos. Cuando te hayas asegurado de que ese proceso está detenido definitivamente, `assumeCommandPublisherSends` registra que sus comandos pueden haberse entregado. No se vuelven a enviar nunca y terminan con un resultado desconocido.

## zh-CN

- **控制保持可以拒绝操作（预览）。** 平台运维人员可以逐个把租户从 `SHADOW` 切换到 `ENFORCE`。在该模式下，有效的保持会以 `CONTROL_HOLD` 拒绝它所覆盖的共享配置写入和命令，人员自己直接发起的操作除外。升级不会切换任何租户：在 `SHADOW` 下，保持会立即记录，不会阻止任何操作。参见[强制执行控制保持](../guides/enforcing-control-holds.md)。
  - 只有在 v2.0 上、写入者普查已开启时创建的租户才能切换。从 v1.18 升级而来的租户会一直处于 `SHADOW`。
  - 只有通过 MQTT 3.1.1 发送的命令受到覆盖，因此租户强制执行期间，HTTP 命令拉取、期望配置、MQTT 5 连接和固件更新都会关闭。
  - 管理 API 可以请求强制执行、中止请求，并在运维人员确认随之失效的保持之后让租户返回 `SHADOW`。`tenantControlAdmissionReadiness` 会指出阻止租户切换的原因。
  - 如果某个命令投递进程在发送过程中停止，所有租户的强制执行都会被阻止。`blockedCommandPublishers` 会列出这些进程。在你确认该进程已彻底停止后，`assumeCommandPublisherSends` 会记录其命令可能已送达。这些命令绝不会重新发送，并以结果未知告终。
