---
section: before-upgrade
---

## en

- **Tenant purge during a rolling upgrade.** Before purging a tenant, finish rolling all pods that publish device commands, desired state or device reports. Older pods can replay buffered messages after purge. Allow one extra NATS connection per `command-delivery`, `device-management` and `update-management` pod and per `event-sources` pod that forwards reports from the MQTT store. Commands refused during reconnect stay queued for retry. The forwarder keeps a report unacknowledged while waiting for the link. After reconnecting, it forwards the report only if the MQTT store still holds it. If the extra connection has never been established and a report has waited about one hour for it, `event-sources` fails its liveness check so that Kubernetes restarts the pod. Make sure the broker's connection limit leaves room for it. Command responses retain their existing buffering.

## es

- **Purga de inquilinos durante una actualización gradual.** Antes de purgar un inquilino, termine de actualizar todos los pods que publican comandos de dispositivos, estado deseado o informes de dispositivos. Los pods antiguos pueden reenviar mensajes almacenados en búfer después de la purga. Reserve una conexión adicional a NATS por cada pod de `command-delivery`, `device-management` y `update-management` y por cada pod de `event-sources` que reenvíe informes desde el almacén MQTT. Los comandos rechazados durante la reconexión quedan en cola para reintentarlos. Mientras espera a que se restablezca la conexión, el servicio mantiene el informe sin confirmar. Cuando se restablece la conexión, solo lo reenvía si sigue en el almacén MQTT. Si la conexión adicional nunca se ha establecido y un informe lleva alrededor de una hora esperándola, `event-sources` deja de superar la comprobación de actividad (liveness) para que Kubernetes reinicie el pod. Asegúrese de que el límite de conexiones del broker deje espacio para ella. Las respuestas a comandos conservan el búfer actual.

## zh-CN

- **滚动升级期间清除租户。** 清除租户之前，请等待所有发布设备命令、期望状态或设备报告的 Pod 完成滚动升级。旧版 Pod 可能在清除后重新发送缓冲的消息。请为 `command-delivery`、`device-management` 和 `update-management` 的每个 Pod，以及从 MQTT 存储转发报告的每个 `event-sources` Pod 各预留一个额外的 NATS 连接。重连期间被拒绝的命令会留在队列中等待重试。转发程序在等待连接恢复时会让报告保持未确认状态。连接恢复后，转发程序只会转发 MQTT 存储中仍然存在的报告。如果这个额外的连接从未建立成功，并且有报告已为此等待约一小时，`event-sources` 的存活检查（liveness）就会失败，以便 Kubernetes 重启该 Pod。请确保消息代理的连接数上限为该连接留有余量。命令响应仍沿用现有的缓冲机制。
