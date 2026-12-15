---
section: whats-new
---

## en

- **Stream recovery and checkpoints.** If `dcctl` cannot confirm it still holds the cluster lock, it stops before the next write and names the blocked step. Check cluster connectivity and which operator holds the lock before retrying.

## es

- **Recuperación de flujos y puntos de control.** Si `dcctl` no puede confirmar que conserva el bloqueo del clúster, se detiene antes de la siguiente escritura e indica el paso bloqueado. Antes de volver a intentarlo, compruebe la conexión con el clúster y quién tiene el bloqueo.

## zh-CN

- **流恢复和检查点。** 如果 `dcctl` 无法确认自己仍持有集群锁，就会在下一次写入前停止并指出受阻的步骤。重试前，请检查集群连接并确认哪位操作员持有锁。
