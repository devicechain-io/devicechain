---
section: whats-new
---

## en

- **Direct writes to SHARED attributes.** Before locking the device, a direct write waits up to 100 ms for control evidence. The service records the SHADOW verdict, such as `ADMITTED` or `MANUAL_OVER_HOLD`. Late, unavailable, invalid or expired evidence can yield `UNKNOWN`, as can an unresolved scope. Bulk changes and imports still check without waiting. The SHADOW verdict does not block the write.

## es

- **Escritura directa de atributos SHARED.** Antes de bloquear el dispositivo, el servicio espera hasta 100 ms para obtener los datos de control y registra el veredicto en modo SHADOW, por ejemplo `ADMITTED` o `MANUAL_OVER_HOLD`. El resultado puede ser `UNKNOWN` si los datos llegan tarde, no están disponibles, no son válidos o han caducado, o si no se puede determinar el ámbito. Los cambios masivos y las importaciones siguen haciendo la comprobación sin esperar. El veredicto en modo SHADOW no impide la escritura.

## zh-CN

- **直接写入 SHARED 属性。** 锁定设备前，服务会等待最多 100 毫秒以获取控制判定所需的信息，并记录 SHADOW 模式下的判定结果，例如 `ADMITTED` 或 `MANUAL_OVER_HOLD`。如果信息未及时返回、无法获取、无效或已过期，或是无法确定适用范围，判定结果仍可能为 `UNKNOWN`。批量变更和导入仍然只检查当时已有的信息，无需等待。SHADOW 模式下的判定不会阻止写入。
