---
section: whats-new
---

## en

- **Intents that act on devices (Preview, off by default).** A tenant administrator can let one approved intent change its configuration key on the reviewed devices. It does so in bulk changes of up to 50 devices, at least 15 minutes apart, and stops by itself when too many devices fail or do not answer. `stopIntentExecution` stops it before the next device, and it also stops within five minutes when the automation area no longer confirms the approval. An approval can start an intent once. **It works only in a tenant that does not enforce control holds and claims**; elsewhere it is refused with `DESIRED_CONFIGURATION_CLOSED`. The operator enables it with `DC_INTENT_EXECUTION_PREVIEW_ENABLED` on device-management once every pod runs this version, then the administrator enables it for the tenant. `activationServed` is now true: this release can let an intent act, and none may until both are on. See [Let one approved intent act](../guides/intents.md#acting-intents).

## es

- **Intenciones que actúan sobre los dispositivos (versión preliminar, desactivada de forma predeterminada).** Un administrador del tenant puede permitir que una intención aprobada cambie su clave de configuración en los dispositivos revisados. Lo hace en cambios masivos de hasta 50 dispositivos, con al menos 15 minutos entre ellos, y se detiene sola cuando fallan o no responden demasiados dispositivos. `stopIntentExecution` la detiene antes del siguiente dispositivo, y también se detiene en un máximo de cinco minutos cuando el área de automatización deja de confirmar la aprobación. Una aprobación puede iniciar una intención una sola vez. **Solo funciona en un tenant que no aplica las retenciones de control y las reclamaciones**; en los demás se rechaza con `DESIRED_CONFIGURATION_CLOSED`. El operador la habilita con `DC_INTENT_EXECUTION_PREVIEW_ENABLED` en device-management cuando todos los pods ejecuten esta versión, y después el administrador la habilita para el tenant. `activationServed` ahora es verdadero: esta entrega puede permitir que una intención actúe, y ninguna puede hacerlo hasta que ambos estén activados. Consulta [Permitir que una intención aprobada actúe](../guides/intents.md#acting-intents).

## zh-CN

- **对设备执行操作的意图（预览，默认关闭）。** 租户管理员可以允许一个已批准的意图在已审核的设备上更改其配置键。它通过每次最多 50 台设备、至少间隔 15 分钟的批量变更执行，并在失败或未响应的设备过多时自动停止。`stopIntentExecution` 会在更改下一台设备之前将其停止；当自动化区域不再确认批准时，它也会在五分钟内停止。一个批准只能启动意图一次。**仅适用于未强制执行控制保持和声明的租户**；在其他租户中会以 `DESIRED_CONFIGURATION_CLOSED` 拒绝。所有 Pod 都运行此版本后，运维人员在 device-management 上通过 `DC_INTENT_EXECUTION_PREVIEW_ENABLED` 启用它，然后由管理员为租户启用。`activationServed` 现在为 true：此版本可以允许意图执行，但在两者都开启之前没有任何意图可以执行。参见[允许一个已批准的意图执行](../guides/intents.md#acting-intents)。
