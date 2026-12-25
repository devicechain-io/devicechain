---
section: whats-new
order: 256
---

## en

- **Database schema verification at startup.** If a query times out, the pod log identifies the query and Kubernetes restarts the pod to retry. A lock or a busy database is a likely cause. During a retry, find the waiting session in PostgreSQL's `pg_stat_activity` and use `pg_blocking_pids(pid)` to identify blocking sessions.

## es

- **Verificación del esquema de la base de datos al arrancar.** Si una consulta agota el tiempo de espera, el registro del pod identifica la consulta y Kubernetes reinicia el pod para volver a intentarlo. La causa probable es un bloqueo o una base de datos ocupada. Durante un reintento, localiza la sesión en espera en `pg_stat_activity` de PostgreSQL y usa `pg_blocking_pids(pid)` para identificar las sesiones que la bloquean.

## zh-CN

- **启动时验证数据库架构。** 如果查询超时，Pod 日志会指出是哪条查询，Kubernetes 会重启 Pod 以重试。可能的原因是锁等待或数据库繁忙。重试期间，在 PostgreSQL 的 `pg_stat_activity` 中找到等待中的会话，再用 `pg_blocking_pids(pid)` 找出阻塞它的会话。
