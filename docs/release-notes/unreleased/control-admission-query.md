---
section: whats-new
---

## en

- **Control holds: ask what admission would say (Preview).** device-management serves a new read-only query, `controlAdmission`, that answers what control admission would say about one effect (an origin class, direct or bulk, on one attribute or command key) on each of up to 500 devices. It needs `device:read`. See [control holds](../guides/control-holds.md#admission).
  - **It is evidence only: nothing is refused in this release.** No answer stops, delays or re-routes anything, `enforced` is always `false`, and `WOULD_REFUSE` must not be treated as a refusal. The query takes no lock and changes nothing.
  - Each entry answers `EVALUATED` with the raw `outcome` (`ADMITTED`, `MANUAL_OVER_HOLD`, `WOULD_REFUSE`), or `DEVICE_NOT_FOUND`, `UNRESOLVED_SCOPE` or `UNAVAILABLE`, which are no evidence either way. `claimGeneration` is a decimal string, and is null for a member with limited access that does not hold `control:hold`. When the evidence cannot be read at all the request fails with the error code `CONTROL_ADMISSION_UNAVAILABLE` and no data.
  - A platform service may describe any effect. Every other caller is judged as itself: naming another writer, or an origin class above its own, is refused `INVALID_VALUE`.
  - The deciding claim's token is told only to a caller that could read that claim: not without `control:hold`, and not to a member with limited access for a claim outside it. Such a member is answered `DEVICE_NOT_FOUND` for a device outside its access, exactly as for a missing one, and without `control:hold` is answered only from the claims inside its access.
  - `ControlClaim` gains `scopeState` (`RESOLVED` or `UNRESOLVED`): whether the claim's scope can be resolved to devices right now. For a member with limited access, a device or group no longer inside its access answers `UNRESOLVED`.

## es

- **Retenciones de control: pregunta qué diría la admisión (vista previa).** device-management ofrece una nueva consulta de solo lectura, `controlAdmission`, que responde qué diría la admisión de control sobre un efecto (una clase de origen, directo o masivo, sobre una clave de atributo o de comando) en cada uno de hasta 500 dispositivos. Requiere `device:read`. Consulta [retenciones de control](../guides/control-holds.md#admission).
  - **Es solo evidencia: en esta versión no se rechaza nada.** Ninguna respuesta detiene, retrasa ni redirige nada, `enforced` es siempre `false`, y `WOULD_REFUSE` no debe tratarse como un rechazo. La consulta no toma ningún bloqueo y no cambia nada.
  - Cada entrada responde `EVALUATED` con el `outcome` sin procesar (`ADMITTED`, `MANUAL_OVER_HOLD`, `WOULD_REFUSE`), o bien `DEVICE_NOT_FOUND`, `UNRESOLVED_SCOPE` o `UNAVAILABLE`, que no son evidencia en ningún sentido. `claimGeneration` es una cadena decimal, y es null para un miembro con acceso limitado que no tiene `control:hold`. Cuando la evidencia no se puede leer en absoluto, la solicitud falla con el código de error `CONTROL_ADMISSION_UNAVAILABLE` y sin datos.
  - Un servicio de la plataforma puede describir cualquier efecto. Cualquier otro llamante se evalúa como él mismo: indicar otro escritor, o una clase de origen superior a la suya, se rechaza con `INVALID_VALUE`.
  - El token de la reclamación decisiva solo se comunica a quien podría leer esa reclamación: no sin `control:hold`, y no a un miembro con acceso limitado cuando la reclamación queda fuera de él. A ese miembro se le responde `DEVICE_NOT_FOUND` para un dispositivo fuera de su acceso, exactamente igual que para uno que no existe, y sin `control:hold` solo se le responde a partir de las reclamaciones dentro de su acceso.
  - `ControlClaim` incorpora `scopeState` (`RESOLVED` o `UNRESOLVED`): si el ámbito de la reclamación se puede resolver a dispositivos en este momento. Para un miembro con acceso limitado, un dispositivo o grupo que ya no está dentro de su acceso responde `UNRESOLVED`.

## zh-CN

- **控制保持：询问准入会给出什么结论（预览）。** device-management 提供了一个新的只读查询 `controlAdmission`，它回答控制准入对最多 500 台设备中每台设备上的一个效果（某个来源类别、直接或批量、作用于某个属性键或命令键）会给出什么结论。它需要 `device:read`。参见[控制保持](../guides/control-holds.md#admission)。
  - **它只是证据：此版本不拒绝任何操作。** 任何回答都不会阻止、延迟或改道任何操作，`enforced` 始终为 `false`，不得把 `WOULD_REFUSE` 当作拒绝。该查询不获取任何锁，也不更改任何内容。
  - 每个条目要么返回 `EVALUATED` 及原始的 `outcome`（`ADMITTED`、`MANUAL_OVER_HOLD`、`WOULD_REFUSE`），要么返回 `DEVICE_NOT_FOUND`、`UNRESOLVED_SCOPE` 或 `UNAVAILABLE`，后三者不构成任何方向的证据。`claimGeneration` 是十进制字符串；对于没有 `control:hold` 的访问受限成员，它为 null。当证据完全无法读取时，请求会以错误代码 `CONTROL_ADMISSION_UNAVAILABLE` 失败，且不返回数据。
  - 平台服务可以描述任意效果。其他所有调用方都按自身评估：指定其他写入方，或高于自身的来源类别，会以 `INVALID_VALUE` 被拒绝。
  - 起决定作用的声明的令牌只会告知能够读取该声明的调用方：没有 `control:hold` 时不会告知；对于访问受限的成员，范围之外的声明也不会告知。对于其访问范围之外的设备，这类成员得到的回答是 `DEVICE_NOT_FOUND`，与不存在的设备完全相同；没有 `control:hold` 时，其回答只基于其访问范围内的声明。
  - `ControlClaim` 新增 `scopeState`（`RESOLVED` 或 `UNRESOLVED`）：声明的范围此刻能否解析为设备。对于访问受限的成员，已不在其访问范围内的设备或组返回 `UNRESOLVED`。
