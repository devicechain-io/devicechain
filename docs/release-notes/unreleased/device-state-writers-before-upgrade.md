---
section: before-upgrade
---

## en

- **Device-state's default projection writers drop from ten to four per replica.** An instance that never set `projection.writers` in the `device-state` configuration runs four writers per replica after the upgrade, with no other change. Before upgrading, check whether your configuration sets it: an explicit value is kept as written. If you sized the instance around ten writers, expect each replica to hold fewer database connections for the projection. After the upgrade, watch `devicechain_devicestate_state_handoff_depth` and the age of live state under your normal peak load. Raise `projection.writers` only after measuring sustained throughput and latency: in sustained-load tests, ten writers backed up waiting on the same device rows and throughput collapsed, while four kept up at 20,000 events per second across two replicas. The value must stay below `rdbConfiguration.maxOpenConnections`.

## es

- **Los escritores de proyección predeterminados de `device-state` bajan de diez a cuatro por réplica.** Una instancia que nunca configuró `projection.writers` en la configuración de `device-state` ejecuta cuatro escritores por réplica tras la actualización, sin ningún otro cambio. Antes de actualizar, comprueba si tu configuración lo define: un valor explícito se conserva tal cual. Si dimensionaste la instancia en torno a diez escritores, cada réplica mantendrá menos conexiones de base de datos para la proyección. Después de actualizar, observa `devicechain_devicestate_state_handoff_depth` y la antigüedad del estado en vivo con tu carga pico habitual. Sube `projection.writers` solo después de medir el rendimiento y la latencia sostenidos: en pruebas de carga sostenida, diez escritores se bloqueaban esperando las mismas filas de dispositivos y el rendimiento se desplomaba, mientras que cuatro mantuvieron 20 000 eventos por segundo entre dos réplicas. El valor debe seguir siendo menor que `rdbConfiguration.maxOpenConnections`.

## zh-CN

- **`device-state` 的默认投影写入器数量从每个副本 10 个降为 4 个。** 从未在 `device-state` 配置中设置 `projection.writers` 的实例，升级后每个副本会运行 4 个写入器，无需其他改动。升级前请检查你的配置是否设置了该值：显式设置的值会原样保留。如果你是按 10 个写入器来规划实例规模的，每个副本用于投影的数据库连接会相应减少。升级后，请在日常峰值负载下观察 `devicechain_devicestate_state_handoff_depth` 和实时状态的滞后。只有在测量过持续吞吐量和延迟之后，才应调高 `projection.writers`：在持续负载测试中，10 个写入器会因等待相同的设备行而积压，吞吐量骤降，而 4 个写入器在两个副本上保持了每秒 20,000 个事件。该值必须小于 `rdbConfiguration.maxOpenConnections`。
