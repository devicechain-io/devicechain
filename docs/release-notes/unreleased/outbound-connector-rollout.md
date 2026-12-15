---
section: whats-new
---

## en

- During rolling upgrades, older pods can no longer time out a LoRaWAN downlink after a newer pod records its acknowledgment. Renaming a published connector on a newer pod protects its history and credentials from a concurrent delete by an older pod. Rollback returns the connector it updated even if another connector takes its token.

## es

- Durante una actualización gradual, los pods anteriores ya no pueden marcar como agotado el tiempo de espera de un mensaje descendente LoRaWAN cuyo acuse de recibo ya registró un pod nuevo. Al cambiar el nombre de un conector publicado en un pod nuevo, se protegen su historial y sus credenciales frente a una eliminación simultánea desde un pod anterior. La reversión devuelve el conector actualizado aunque otro conector reutilice su token.

## zh-CN

- 滚动升级期间，新版 Pod 记录 LoRaWAN 下行消息的确认后，旧版 Pod 不会再将该消息标记为超时。在新版 Pod 上重命名已发布的连接器时，旧版 Pod 的并发删除操作不会再删除该连接器的历史记录和凭据。即使其他连接器复用了原令牌，回滚操作也会返回实际更新的连接器。
