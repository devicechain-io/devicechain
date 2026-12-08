---
section: whats-new
---

## en

- **A hold that expires while a command is being claimed is still recorded as a refusal.** When a matching control hold verdict expires between a device claiming a command and the claim being journaled, the `SHADOW` journal now records `WOULD_REFUSE` / `CONTROL_HOLD`.

## es

- **Una retención que caduca mientras se reclama un comando se sigue registrando como rechazo.** Si un veredicto de retención de control aplicable caduca entre el momento en que el dispositivo reclama un comando y el registro de la reclamación, el diario en modo `SHADOW` ahora registra `WOULD_REFUSE` / `CONTROL_HOLD`.

## zh-CN

- **在命令被声明期间过期的保持仍会记录为拒绝。** 如果匹配的控制保持裁决在设备声明命令之后、写入日志之前过期，`SHADOW` 日志现在会将该次声明记录为 `WOULD_REFUSE` / `CONTROL_HOLD`。
