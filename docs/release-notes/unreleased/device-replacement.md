---
section: whats-new
order: 128
---

## en

- **Replacing a device's hardware closes the old unit's work first.** Before the new unit takes over, the platform closes the commands and firmware updates meant for the old one and ends its connection. If a replacement stops part way, anyone who may change devices can continue it.
  - The history says whether everything was closed, or whether an operator confirmed what could not be ruled out. A tenant that does not enforce control holds always needs that confirmation.
  - Rules can still combine readings of both units.
  - Replacement needs update-management. An installation without it cannot replace devices.
  - `DeviceReplaceResult.sessionsEnded` is new in the GraphQL schema. `false` means that the platform could not confirm that the old unit's sessions ended. The result still carries the new unit's one-time credential.

## es

- **Al sustituir el hardware de un dispositivo se cierra antes el trabajo de la unidad anterior.** Antes de que la unidad nueva tome el relevo, la plataforma cierra los comandos y las actualizaciones de firmware destinados a la anterior y termina su conexión. Si una sustitución se detiene a medias, puede continuarla cualquiera que pueda modificar dispositivos.
  - El historial indica si se cerró todo o si un operador confirmó lo que no se podía descartar. Un inquilino que no aplica las retenciones de control siempre necesita esa confirmación.
  - Las reglas todavía pueden combinar lecturas de ambas unidades.
  - La sustitución necesita update-management. Una instalación sin él no puede sustituir dispositivos.
  - `DeviceReplaceResult.sessionsEnded` es nuevo en el esquema de GraphQL. `false` indica que la plataforma no pudo confirmar que las sesiones de la unidad anterior terminaron. El resultado incluye igualmente la credencial de un solo uso de la unidad nueva.

## zh-CN

- **更换设备硬件时，会先关闭旧设备的工作。** 在新设备接替之前，平台会关闭发给旧设备的命令和固件更新，并结束其连接。如果更换中途停止，任何有权修改设备的人都可以继续。
  - 历史记录会说明是全部工作均已关闭，还是由操作员确认了无法排除的情况。未强制执行控制保持的租户始终需要该确认。
  - 规则仍可能同时使用两台设备的读数。
  - 更换需要 update-management。未安装它的实例无法更换设备。
  - GraphQL 架构新增 `DeviceReplaceResult.sessionsEnded`。`false` 表示平台无法确认旧设备的会话已结束。结果仍会包含新设备的一次性凭据。
