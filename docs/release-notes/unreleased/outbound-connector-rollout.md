---
section: before-upgrade
---

## en

- **Confirmed LoRaWAN downlinks.** A v1.17 outbound-connectors pod saves a device acknowledgement or a confirmed drop before transmission (`NOT_DELIVERED`) so it can retry publishing the result. Older pods cannot time out a result saved this way. Keep upgraded pods running to finish retries. If a v1.16 pod handled the report and publication failed, check the network server’s records before resending a command.
- **Connector changes.** Avoid renaming and deleting the same connector concurrently until all outbound-connectors pods have upgraded. A v1.17 rename protects a published connector’s history and credentials from a v1.16 delete. If deletion reports a conflict, refresh the list and verify the connector before retrying.

## es

- **Mensajes descendentes LoRaWAN confirmados.** Un pod de outbound-connectors de v1.17 guarda el acuse de recibo del dispositivo o la confirmación de que el mensaje se descartó antes de transmitirse (`NOT_DELIVERED`) para poder reintentar la publicación del resultado. Los pods anteriores no pueden marcar como agotado el tiempo de espera de un resultado guardado así. Mantén en ejecución los pods actualizados para completar los reintentos. Si un pod de v1.16 procesó el informe y falló la publicación, consulta los registros del servidor de red antes de reenviar el comando.
- **Cambios en los conectores.** Hasta que se actualicen todos los pods de outbound-connectors, evita cambiar el nombre de un conector y eliminarlo a la vez. Al cambiar el nombre de un conector publicado en v1.17, se protegen su historial y sus credenciales frente a una eliminación desde v1.16. Si la eliminación indica un conflicto, actualiza la lista y verifica el conector antes de volver a intentarlo.

## zh-CN

- **需要确认的 LoRaWAN 下行消息。** v1.17 的 outbound-connectors Pod 会保存设备回执或消息在发射前已被丢弃的确切记录（`NOT_DELIVERED`），以便在结果发布失败时重试。旧版 Pod 无法将这样保存的结果标记为超时。请保持新版 Pod 运行，以便完成重试。如果报告由 v1.16 Pod 处理且结果发布失败，请在重发命令前核对网络服务器的记录。
- **连接器变更。** 在所有 outbound-connectors Pod 升级完成前，请避免同时重命名和删除同一连接器。在 v1.17 上重命名已发布的连接器时，v1.16 上的并发删除操作无法删除其历史记录和凭据。如果删除时提示冲突，请刷新列表并核对连接器后再重试。
