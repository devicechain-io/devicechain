---
section: whats-new
---

## en

- **The inactivity sweep no longer deadlocks with device-state writers.** Under heavy event load the periodic sweep that marks silent devices offline could, rarely, form a lock cycle with a batch of device-state writes, and PostgreSQL aborted one of the two after a one-second stall (`deadlock detected` in the device-state log). The sweep now takes its rows in the same order the writers do, so the cycle cannot form. Nothing to do: while older device-state pods are still running during the upgrade, their sweeps keep the old behaviour until they are replaced.

## es

- **El barrido de inactividad ya no entra en interbloqueo con los escritores de device-state.** Con mucha carga de eventos, el barrido periódico que marca como desconectados los dispositivos silenciosos podía, en raras ocasiones, formar un ciclo de bloqueos con un lote de escrituras de device-state, y PostgreSQL abortaba uno de los dos tras una espera de un segundo (`deadlock detected` en el registro de device-state). Ahora el barrido toma sus filas en el mismo orden que los escritores, así que el ciclo no puede formarse. No hay que hacer nada: mientras los pods antiguos de device-state sigan en marcha durante la actualización, sus barridos conservan el comportamiento anterior hasta que se reemplacen.

## zh-CN

- **不活跃扫描不再与 device-state 写入方发生死锁。** 在事件负载很高时，将静默设备标记为离线的定期扫描偶尔会与一批 device-state 写入形成锁环，PostgreSQL 会在停顿一秒后中止其中之一（device-state 日志中出现 `deadlock detected`）。现在扫描按照与写入方相同的顺序获取行，因此不会再形成锁环。无需任何操作：升级期间仍在运行的旧 device-state Pod 在被替换之前，其扫描保持原有行为。
