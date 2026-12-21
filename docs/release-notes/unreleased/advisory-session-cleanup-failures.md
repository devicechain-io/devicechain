---
section: whats-new
---

## en

- **Session lock cleanup is counted.** `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` counts lock releases at the end of a background pass that could not be confirmed. A pass whose own work succeeded still reports success, so this counter is the signal that its lock was left to the end of its database session. It is expected to be zero. See the metrics reference.

## es

- **Se cuentan las limpiezas fallidas de bloqueos de sesión.** `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` cuenta las liberaciones de bloqueo al final de una pasada en segundo plano que no se pudieron confirmar. Una pasada cuyo trabajo tuvo éxito sigue informando éxito, así que este contador es la señal de que su bloqueo quedó pendiente hasta el final de su sesión de base de datos. Se espera que sea cero. Consulte la referencia de métricas.

## zh-CN

- **会话锁清理失败现在会被计数。** `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` 统计后台任务运行结束时无法确认的锁释放次数。自身工作成功的运行仍报告成功，因此该计数器表明其锁要等到数据库会话结束才会释放。预期为零。详见指标参考。
