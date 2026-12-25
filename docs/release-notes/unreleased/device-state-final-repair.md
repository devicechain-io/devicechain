---
section: whats-new
order: 702
---

## en

- **A device's last reading is no longer lost after repeated merge failures.** When the live-state merge for a reading failed on every delivery attempt, the reading was settled without being applied. Device state now repairs it, keeps a newer reading if one has already arrived, and tries again if the repair fails. When two replicas change the same device's state at once, the loser retries at once instead of waiting for redelivery.

## es

- **La última lectura de un dispositivo ya no se pierde tras fallos repetidos de fusión.** Cuando la fusión del estado en vivo de una lectura fallaba en todos los intentos de entrega, la lectura se daba por resuelta sin aplicarse. Ahora el estado de dispositivo la repara, conserva una lectura más reciente si ya había llegado y lo intenta de nuevo si la reparación falla. Cuando dos réplicas cambian a la vez el estado del mismo dispositivo, la que pierde reintenta de inmediato en lugar de esperar una nueva entrega.

## zh-CN

- **设备的最后一次读数不再因反复合并失败而丢失。** 以前，当某个读数的实时状态合并在每次投递尝试中都失败时，该读数会在未应用的情况下被视为已处理。现在设备状态服务会修复它，在已有更新读数时保留更新的那个，并在修复失败时重试。两个副本同时更改同一设备的状态时，落败的一方会立即重试，而不必等待重新投递。
