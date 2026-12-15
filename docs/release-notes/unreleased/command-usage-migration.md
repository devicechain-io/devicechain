---
section: before-upgrade
---

## en

- **Command usage metering.** The upgrade installs database triggers in command-delivery that count accepted commands, including commands written by older pods during the rollout. If long-running command writes prevent the migration from taking its locks after five short attempts, let the blocking transactions finish and retry the upgrade.

## es

- **Medición del uso de comandos.** La actualización instala en command-delivery disparadores de base de datos que cuentan los comandos aceptados, incluidos los que escriben los pods anteriores durante el despliegue. Si escrituras de comandos de larga duración impiden que la migración obtenga sus bloqueos tras cinco intentos breves, espere a que terminen las transacciones que los retienen y vuelva a intentar la actualización.

## zh-CN

- **命令用量计量。** 升级会在 command-delivery 中安装数据库触发器，用于统计已接受的命令，包括滚动升级期间旧版 Pod 写入的命令。如果长时间运行的命令写入导致迁移在五次短暂尝试后仍无法获得锁，请等待持有锁的事务结束后重试升级。
