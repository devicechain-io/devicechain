---
section: whats-new
---

## en

- **Session lock cleanup is counted.** `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` counts lock releases at the end of a background pass that could not be confirmed. `reason="error"` means the unlock failed or timed out and the lock may stay held until the database session ends. `reason="not_held"` means PostgreSQL reported that the session no longer held the lock. The pass keeps its original result in either case. It is expected to be zero. See the metrics reference.

## es

- **Se cuentan las limpiezas fallidas de bloqueos de sesión.** `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` cuenta las liberaciones de bloqueo al final de una pasada en segundo plano que no se pudieron confirmar. `reason="error"` indica que la liberación falló o agotó el tiempo de espera y que el bloqueo puede seguir activo hasta que termine la sesión de base de datos. `reason="not_held"` indica que PostgreSQL informó de que la sesión ya no tenía el bloqueo. En ambos casos, la pasada conserva su resultado original. Se espera que sea cero. Consulte la referencia de métricas.

## zh-CN

- **会话锁清理失败现在会被计数。** `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` 统计后台任务运行结束时无法确认的锁释放次数。`reason="error"` 表示释放失败或超时，锁可能要等到数据库会话结束才会释放。`reason="not_held"` 表示 PostgreSQL 报告该会话已不再持有该锁。两种情况下，任务均保留原有运行结果。预期为零。详见指标参考。
