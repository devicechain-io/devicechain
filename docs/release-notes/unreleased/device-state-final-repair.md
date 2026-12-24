---
section: whats-new
---

## en

- **A device's last reading is no longer lost after repeated merge failures.** When the live-state merge for a reading failed on every delivery attempt, the reading used to be settled without being applied, so a replacement process found no state for the device. Device state now repairs such a reading through the same tenant-checked merge and keeps a newer reading if one has already arrived. If the repair itself fails, the reading stays pending and is tried again. Pods still running the previous release keep the old behaviour until they are drained. Counts of dropped readings and their identity labels are not replayed by the repair.

## es

- **La última lectura de un dispositivo ya no se pierde tras fallos repetidos de fusión.** Cuando la fusión del estado en vivo de una lectura fallaba en todos los intentos de entrega, la lectura se daba por resuelta sin aplicarse, de modo que un proceso de reemplazo no encontraba estado para el dispositivo. Ahora el estado de dispositivo repara esa lectura con la misma fusión verificada por inquilino y conserva una lectura más reciente si ya había llegado. Si la propia reparación falla, la lectura sigue pendiente y se reintenta. Los pods que aún ejecutan la versión anterior mantienen el comportamiento previo hasta que se drenen. La reparación no reproduce los recuentos de lecturas descartadas ni sus etiquetas de identidad.

## zh-CN

- **设备的最后一次读数不再因反复合并失败而丢失。** 以前，当某个读数的实时状态合并在每次投递尝试中都失败时，该读数会在未应用的情况下被视为已处理，替换进程因此找不到该设备的状态。现在设备状态服务会通过同样经租户校验的合并来修复这类读数，并在已有更新读数时保留更新的那个。若修复本身失败，读数保持待处理并会重试。仍在运行上一版本的 Pod 在被排空之前保持原有行为。修复不会重放已丢弃读数的计数及其身份标签。
