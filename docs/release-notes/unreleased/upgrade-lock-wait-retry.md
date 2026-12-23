---
section: whats-new
---

## en

- **An upgrade no longer stops on a lock timeout it could have retried.** When a database lock was granted at the very end of its wait, an upgrade from v1.18 could stop with a timeout error and had to be started again. The step now rolls back and retries within the same time limit.

## es

- **Una actualización ya no se detiene por un tiempo de espera de bloqueo que podía reintentar.** Cuando un bloqueo de la base de datos se concedía justo al final de su espera, una actualización desde v1.18 podía detenerse con un error de tiempo de espera y había que volver a iniciarla. Ahora el paso revierte y reintenta dentro del mismo límite de tiempo.

## zh-CN

- **升级不再因本可重试的锁超时而中止。** 当数据库锁恰好在等待期限的最后时刻获得时，从 v1.18 升级可能因超时错误而中止，需要重新开始升级。现在该步骤会在同一时间限制内回滚并重试。
