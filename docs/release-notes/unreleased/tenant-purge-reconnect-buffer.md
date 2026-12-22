---
section: before-upgrade
---

## en

- **Tenant purge during a rolling upgrade.** Before purging a tenant, finish rolling all pods that publish device commands or desired state. Older pods can replay buffered messages after purge. Allow one extra NATS connection per `command-delivery`, `device-management` and `update-management` pod. Commands refused during reconnect stay queued for retry. Command responses retain their existing buffering.

## es

- **Purga de inquilinos durante una actualización gradual.** Antes de purgar un inquilino, termine de actualizar todos los pods que publican comandos de dispositivos o estado deseado. Los pods antiguos pueden reenviar mensajes almacenados en búfer después de la purga. Reserve una conexión adicional a NATS por cada pod de `command-delivery`, `device-management` y `update-management`. Los comandos rechazados durante la reconexión quedan en cola para reintentarlos. Las respuestas a comandos conservan el búfer actual.

## zh-CN

- **滚动升级期间清除租户。** 清除租户之前，请等待所有发布设备命令或期望状态的 Pod 完成滚动升级。旧版 Pod 可能在清除后重新发送缓冲的消息。请为 `command-delivery`、`device-management` 和 `update-management` 的每个 Pod 各预留一个额外的 NATS 连接。重连期间被拒绝的命令会留在队列中等待重试。命令响应仍沿用现有的缓冲机制。
