---
section: whats-new
order: 71
---

## en

- **Bulk changes under a control hold are recorded reliably.** In SHADOW mode, when a bulk configuration change writes to a device under a control hold, the journal now records much more reliably that the hold would have refused the write, instead of `UNKNOWN`. To do so, each line of a tenant that uses control holds can wait up to 100 ms before it is written. What is written does not change.

## es

- **Los cambios masivos bajo una retención de control se registran con fiabilidad.** En modo SHADOW, cuando un cambio masivo de configuración escribe en un dispositivo bajo una retención de control, el registro ahora indica con mucha más fiabilidad que la retención habría rechazado la escritura, en lugar de `UNKNOWN`. Para ello, cada línea de un inquilino que usa retenciones de control puede esperar hasta 100 ms antes de escribirse. Lo que se escribe no cambia.

## zh-CN

- **可靠地记录控制保留下的批量变更。** 在 SHADOW 模式下，当批量配置变更写入受控制保留覆盖的设备时，日志现在能更可靠地记录控制保留本会拒绝该写入，而不是记录为 `UNKNOWN`。为此，使用控制保留的租户的每一行在写入前最多可能等待 100 毫秒。写入的内容不变。
