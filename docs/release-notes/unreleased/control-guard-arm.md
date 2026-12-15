---
section: before-upgrade
---

## en

- **Control admission stays in SHADOW.** The upgrade enables database triggers in device-management and command-delivery. If long-running writes prevent the migration from taking its locks after three short attempts, let the transaction finish and retry the upgrade. During the roll, pods from the previous release can report `DATABASE_GUARD_INCORRECT`. Check again after all pods have updated. PostgreSQL session names now identify the build, pod and pool for these services and update-management when enabled.

## es

- **La admisión de control sigue en SHADOW.** La actualización activa disparadores de base de datos en device-management y command-delivery. Si escrituras de larga duración impiden que la migración obtenga los bloqueos tras tres intentos breves, espere a que termine la transacción y vuelva a intentar la actualización. Durante el proceso, los pods de la versión anterior pueden indicar `DATABASE_GUARD_INCORRECT`. Compruebe el estado cuando se hayan actualizado todos los pods. Los nombres de sesión de PostgreSQL ahora identifican la compilación, el pod y el grupo de conexiones de estos servicios y de update-management si está habilitado.

## zh-CN

- **控制准入仍处于 SHADOW 模式。** 升级会启用 device-management 和 command-delivery 的数据库触发器。如果长时间运行的写入事务导致迁移三次短暂尝试后仍无法获得锁，请等待事务结束后重试升级。滚动升级期间，上一版本的 Pod 可能会报告 `DATABASE_GUARD_INCORRECT`。请在所有 Pod 更新后再次检查。现在，PostgreSQL 会话名称会标明这两个服务以及已启用的 update-management 的构建标识、Pod 和连接池。
