---
section: whats-new
---

## en

- **Control admission preview.** The tenant readiness check reports `prepared` and `active` separately. The existing `ready` field mirrors `prepared`. Evidence for each writer now includes `writerProtocol`, `canEnforce` and `transports`. A complete writer census is optional for upgrading. This release’s writers still report that enforcement is unavailable, so a complete census alone cannot make a tenant prepared. Enforcement stays off and `active` stays false.

## es

- **Vista previa del control de admisión.** La consulta de preparación del inquilino indica `prepared` y `active` por separado. El campo existente `ready` devuelve el mismo valor que `prepared`. Los datos de cada proceso de escritura ahora incluyen `writerProtocol`, `canEnforce` y `transports`. El censo completo es opcional para actualizar. Los procesos de escritura de esta versión siguen indicando que la aplicación de la política no está disponible, así que un censo completo por sí solo no basta para que el inquilino esté preparado. La aplicación de la política permanece desactivada y `active` sigue en falso.

## zh-CN

- **准入控制预览。** 租户就绪检查分别报告 `prepared` 和 `active`。原有字段 `ready` 的值与 `prepared` 相同。每个写入进程的检查结果新增了 `writerProtocol`、`canEnforce` 和 `transports`。升级时可以省略完整的写入进程清单。本版本的写入进程仍报告强制执行不可用，因此仅凭完整清单无法使租户达到就绪状态。强制执行保持关闭，`active` 仍为 false。
