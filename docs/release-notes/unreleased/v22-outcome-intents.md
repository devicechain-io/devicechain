---
section: whats-new
---

## en

- **Outcome intents (Preview).** An outcome intent describes a result instead of a setting: keep one measurement of one device inside a target band by moving one of its settings in small steps. It is off by default. Turn it on with `outcomeIntentsPreview.enabled`, which also needs `intentExecutionPreview.enabled`, in an upgrade of its own after every automation and device-management pod runs this release.
- **Equipment limits on the device profile (Preview).** The profile's maintainer declares the range, the step size and the waiting times an outcome intent must respect. Publishing checks them against the profile's metrics and configuration keys and freezes them with the version. `dcctl product` files carry them. Declaring limits does not permit any change to a device.
- **Trial and review (Preview).** A published outcome intent first runs as a trial that changes nothing on the device. After 24 hours of sufficient evidence, a person can request a review. Independent reviewers approve or decline it in the approvals inbox, on the evidence frozen when the review was requested. An intent writer for the whole tenant can withdraw a review at any time, even while the Preview is off.
- **Starting (Preview).** Starting an approved outcome intent lets the platform change that one setting on that one device, within the declared limits. It takes a person with the right permissions and a recent second factor, and can be stopped at any time. A setting that was already sent may still be applied after the stop. In this release no equipment is approved for starting: outcome intents can be tried and reviewed, and a start is refused.

## es

- **Intenciones de resultado (vista previa).** Una intención de resultado describe un resultado en lugar de un ajuste: mantener una medición de un dispositivo dentro de una banda objetivo moviendo uno de sus ajustes en pasos pequeños. Está desactivada de forma predeterminada. Actívala con `outcomeIntentsPreview.enabled`, que también necesita `intentExecutionPreview.enabled`, en una actualización aparte cuando todos los pods de automation y device-management ejecuten esta versión.
- **Límites del equipo en el perfil de dispositivo (vista previa).** Quien mantiene el perfil declara el rango, el tamaño del paso y los tiempos de espera que una intención de resultado debe respetar. Al publicar, se comprueban con las métricas y las claves de configuración del perfil y quedan fijados en la versión. Los archivos de `dcctl product` los incluyen. Declarar límites no permite ningún cambio en un dispositivo.
- **Prueba y revisión (vista previa).** Una intención de resultado publicada se ejecuta primero como una prueba que no cambia nada en el dispositivo. Tras 24 horas con pruebas suficientes, una persona puede solicitar una revisión. Revisores independientes la aprueban o la rechazan en la bandeja de aprobaciones, con las pruebas guardadas al solicitar la revisión. Quien puede escribir intenciones en todo el inquilino puede retirar una revisión en cualquier momento, incluso con la vista previa desactivada.
- **Inicio (vista previa).** Iniciar una intención de resultado aprobada permite a la plataforma cambiar ese único ajuste de ese único dispositivo, dentro de los límites declarados. Requiere una persona con los permisos adecuados y un segundo factor reciente, y se puede detener en cualquier momento. Un ajuste que ya se envió puede aplicarse después de detenerla. En esta versión no hay ningún equipo aprobado para el inicio: las intenciones de resultado se pueden probar y revisar, y el inicio se rechaza.

## zh-CN

- **结果意图（预览版）。** 结果意图描述的是结果而不是设置：通过小步调整一台设备的一项设置，使该设备的一项测量值保持在目标范围内。该功能默认关闭。请在所有 automation 和 device-management Pod 都运行此版本之后，通过单独的一次升级启用 `outcomeIntentsPreview.enabled`；它还需要启用 `intentExecutionPreview.enabled`。
- **设备配置文件中的设备限制（预览版）。** 配置文件的维护者声明结果意图必须遵守的范围、步长和等待时间。发布时会根据配置文件的指标和配置键检查这些限制，并将其固定在该版本中。`dcctl product` 文件包含这些限制。声明限制并不允许对设备进行任何更改。
- **试运行和审核（预览版）。** 已发布的结果意图首先以试运行方式运行，不会更改设备上的任何内容。在获得 24 小时的充分证据后，可以申请审核。独立审核人根据申请审核时保存的证据，在审批收件箱中批准或拒绝。拥有租户范围意图写入权限的人员可以随时撤回审核，即使预览功能已关闭。
- **启动（预览版）。** 启动已批准的结果意图后，平台可以在声明的限制内更改该设备的这一项设置。启动需要具有相应权限并在近期完成第二因素验证的人员，并且可以随时停止。停止之前已经发送的设置仍可能在停止后生效。在此版本中，尚无设备获准启动：结果意图可以试运行和审核，但启动会被拒绝。
