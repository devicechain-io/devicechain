---
section: whats-new
---

## en

- **In v2.2 you can write, try out and review outcome intents (Preview), but none can control equipment yet.** An outcome intent sets a target range for one reading on one device. The trial shows how one setting would change in small steps to keep the reading in range. Even after approval, the platform refuses every start request.
- **Enable the Preview.** Outcome intents are off by default. Only the `full` profile installs the automation area. If the area is missing, add it with `dcctl enable-area`. See [Turning the area on](./automation-area.md#enable). Wait until all automation and device-management pods run v2.2. Enable `intentExecutionPreview.enabled` first. Then enable `outcomeIntentsPreview.enabled` in a separate upgrade.
- **Equipment limits.** The device profile maintainer sets the range, step size and wait times for the setting. Publishing checks the limits against the profile's metrics and configuration keys and fixes them for that version. `dcctl product` files include the limits. Declaring limits grants no permission to change the device.
- **Trial readings.** Publishing starts a trial that leaves the device as it is. Only readings the device sends as itself with its own login, certificate or credential count. Readings from gateways, integrations, Sparkplug or LwM2M do not count. After you replace the physical unit, readings sent with an ordinary MQTT login no longer count.
- **Review.** Review is off by default for each tenant. To enable it, someone with tenant-wide `intent:actuation-policy` calls `setIntentActuationPolicy(enabled: true)`. See [Review a published intent](../guides/intents.md#intent-promotion-review). Once the trial has 24 hours of sufficient evidence, you can request a review with tenant-wide `intent:write` and `device:read`.
- **Approvals inbox.** Independent reviewers approve or decline the request using the evidence saved when you requested review. They need `intent:read`, `device:read`, `device:write`, `fleet:operate` and a recent second-factor check. Anyone with tenant-wide `intent:write` can withdraw the review at any time, even with the Preview off.

## es

- **En v2.2 puedes escribir, probar y revisar intenciones de resultado (vista previa), pero ninguna puede controlar equipos todavía.** Una intención de resultado fija un rango objetivo para una lectura de un dispositivo. La prueba muestra cómo cambiaría un ajuste en pequeños pasos para mantener la lectura en ese rango. Incluso después de la aprobación, la plataforma rechaza todos los intentos de inicio.
- **Activa la vista previa.** Las intenciones de resultado están desactivadas por defecto. Solo el perfil `full` instala el área de automatización. Si te falta, añádela con `dcctl enable-area`. Consulta [Activar el área](./automation-area.md#enable). Espera a que todos los pods de automation y device-management ejecuten v2.2. Activa primero `intentExecutionPreview.enabled`. Después activa `outcomeIntentsPreview.enabled` en una actualización aparte.
- **Límites del equipo.** Quien mantiene el perfil de dispositivo define el rango, el tamaño del paso y los tiempos de espera del ajuste. Al publicar, el sistema comprueba los límites con las métricas y las claves de configuración del perfil y los fija para esa versión. Los archivos de `dcctl product` incluyen los límites. Declarar límites no da permiso para cambiar el dispositivo.
- **Lecturas de la prueba.** Al publicar, comienza una prueba que no cambia nada en el dispositivo. Solo cuentan las lecturas que el dispositivo envía en su propio nombre con su inicio de sesión, certificado o credencial. Se excluyen las que llegan por una pasarela, una integración, Sparkplug o LwM2M. Si sustituyes la unidad física, también se excluyen las lecturas enviadas con un inicio de sesión MQTT normal.
- **Revisión.** La revisión está desactivada por defecto en cada inquilino. Para activarla, alguien con `intent:actuation-policy` en todo el inquilino llama a `setIntentActuationPolicy(enabled: true)`. Consulta [Revisar una intención publicada](../guides/intents.md#intent-promotion-review). Tras 24 horas con suficientes datos, puedes pedir una revisión si tienes `intent:write` y `device:read` en todo el inquilino.
- **Bandeja de aprobaciones.** Revisores independientes aprueban o rechazan la solicitud con los datos guardados cuando pediste la revisión. Necesitan `intent:read`, `device:read`, `device:write`, `fleet:operate` y haber verificado hace poco un segundo factor. Quien tenga `intent:write` en todo el inquilino puede retirar la revisión en cualquier momento, incluso con la vista previa desactivada.

## zh-CN

- **在 v2.2 中，你可以编写、试运行和审核结果意图（预览版），但这些意图还不能控制设备。** 结果意图为一台设备的一项读数设定目标范围。试运行会显示，为了让读数保持在范围内，需要如何逐步调整一项设置。即使审核通过，系统也会拒绝所有启动请求。
- **启用预览功能。** 结果意图默认关闭。只有 `full` 部署配置会安装自动化区域。如果还没有该区域，请用 `dcctl enable-area` 添加。参见[启用该区域](./automation-area.md#enable)。等所有 automation 和 device-management Pod 都运行 v2.2 后，先启用 `intentExecutionPreview.enabled`。然后单独升级一次，启用 `outcomeIntentsPreview.enabled`。
- **设备限制。** 设备配置文件的维护者为这项设置指定范围、步长和等待时间。发布时，系统会根据配置文件的指标和配置键检查这些限制，并将其固定在该版本中。`dcctl product` 文件包含这些限制。声明限制不会授予更改设备的权限。
- **试运行读数。** 发布后即开始试运行，设备上的设置不会改变。试运行只计入设备使用自己的登录信息、证书或凭据以自身身份发送的读数。通过网关、集成、Sparkplug 或 LwM2M 发来的读数不计入。更换设备的物理单元后，通过普通 MQTT 登录发送的读数也不再计入。
- **审核。** 每个租户默认关闭审核。要启用审核，拥有租户范围 `intent:actuation-policy` 权限的人员需调用 `setIntentActuationPolicy(enabled: true)`。参见[审核已发布的意图](../guides/intents.md#intent-promotion-review)。试运行满 24 小时且证据充分后，如果你在整个租户内拥有 `intent:write` 和 `device:read` 权限，就可以申请审核。
- **审批收件箱。** 独立审核人根据你申请审核时保存的证据批准或拒绝申请。他们需要拥有 `intent:read`、`device:read`、`device:write` 和 `fleet:operate` 权限，并在近期完成第二因素验证。拥有租户范围 `intent:write` 权限的人员可以随时撤回审核，即使预览功能已关闭。
