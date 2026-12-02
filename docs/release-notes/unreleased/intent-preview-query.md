---
section: whats-new
---

## en

- **Previewing an intent (Preview).** The automation area's new `previewIntent` query takes an intent document and answers what its target holds now: how many devices it has, those devices by the value type their profile declares for the key (the devices whose profile does not declare the key are counted in a row with a null type), and how many hold a value. It also answers `eligibility`: `ELIGIBLE`, or the refusal code `publishIntent` would give about the target, the declarations or an overlap with another intent. Every count is from the desired record: the configuration DeviceChain holds for each device, not what the device has reported.
  - **Eligible does not mean it will be published.** The answer is a snapshot and covers the target, the declarations and the overlap only. Publishing also checks the tenant's observed-devices quota, which a preview does not read, so `publishIntent` may still refuse (`QUOTA_EXCEEDED`).
  - A preview stores nothing. It needs `intent:write` and `device:read` together, and is refused to an agent or a service token (`AGENT_NOT_PERMITTED`) and to a member limited to part of the tenant. One preview runs per tenant in each automation pod at a time; a second in the same pod is refused `CONFLICT` and can be retried. With N replicas, up to N previews can run for one tenant. Its calls to device-management are counted in `devicechain_automation_intent_seam_calls_total`.

## es

- **Previsualizar una intención (vista previa).** La nueva consulta `previewIntent` del área de automatización recibe un documento de intención y responde qué contiene su destino en este momento: cuántos dispositivos tiene, esos dispositivos según el tipo de valor que su perfil declara para la clave (los dispositivos cuyo perfil no declara la clave se cuentan en una fila con tipo nulo) y cuántos tienen un valor. También responde `eligibility`: `ELIGIBLE`, o el código de rechazo que daría `publishIntent` sobre el destino, las declaraciones o un solapamiento con otra intención. Cada recuento procede del registro deseado: la configuración que DeviceChain conserva para cada dispositivo, no lo que el dispositivo ha informado.
  - **Elegible no significa que se vaya a publicar.** La respuesta es una instantánea y cubre solo el destino, las declaraciones y el solapamiento. La publicación comprueba además la cuota de dispositivos observados del inquilino, que una previsualización no lee, así que `publishIntent` aún puede rechazarla (`QUOTA_EXCEEDED`).
  - Una previsualización no almacena nada. Requiere `intent:write` y `device:read` a la vez, y se rechaza a un agente o a un token de servicio (`AGENT_NOT_PERMITTED`) y a un miembro limitado a una parte del inquilino. Se ejecuta una previsualización por inquilino en cada pod de automatización a la vez; una segunda en el mismo pod se rechaza con `CONFLICT` y puede reintentarse. Con N réplicas, pueden ejecutarse hasta N previsualizaciones para un mismo inquilino. Sus llamadas a device-management se cuentan en `devicechain_automation_intent_seam_calls_total`.

## zh-CN

- **预览意图（预览）。** 自动化区域新增的 `previewIntent` 查询接收一份意图文档，并答复其目标当前的情况：目标中有多少设备、这些设备按其配置文件为该键声明的值类型的分布（配置文件未声明该键的设备计入类型为空的一行），以及有多少设备持有值。它还会答复 `eligibility`：`ELIGIBLE`，或者 `publishIntent` 针对目标、声明或与其他意图的重叠会给出的拒绝代码。每个计数都来自期望记录：即 DeviceChain 为每台设备保存的配置，而非设备上报的数据。
  - **符合条件并不表示一定会发布。** 该答复是一个快照，只涵盖目标、声明和重叠。发布时还会检查租户的被观察设备配额，而预览不读取该配额，因此 `publishIntent` 仍可能拒绝（`QUOTA_EXCEEDED`）。
  - 预览不会存储任何内容。它需要同时具备 `intent:write` 和 `device:read`，并且会拒绝代理或服务令牌（`AGENT_NOT_PERMITTED`）以及仅限于租户一部分的成员。在每个自动化 Pod 中，每个租户同一时间只运行一个预览；同一 Pod 中的第二个预览会以 `CONFLICT` 拒绝，可以重试。有 N 个副本时，同一租户最多可同时运行 N 个预览。它对 device-management 的调用计入 `devicechain_automation_intent_seam_calls_total`。
