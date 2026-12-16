---
section: before-upgrade
---

## en

- **Command batch cancellation during a rolling upgrade.** Wait until all command-delivery pods run v1.17 before relying on cancellation to prevent retries. A v1.16 pod can still requeue and resend a command after cancellation. Upgraded pods refuse new claims for cancelled batches. Each upgraded delivery sweep cancels any remaining queued, held or parked commands and counts them in `devicechain_commanddelivery_batch_cancel_commands_total{disposition="reconciled"}`. Cancellation cannot recall a command already sent.

## es

- **Cancelación de lotes de comandos durante una actualización gradual.** Espere a que todos los pods de command-delivery ejecuten la versión 1.17 antes de confiar en la cancelación para impedir reintentos. Un pod de la versión 1.16 aún puede volver a poner en cola y reenviar un comando tras la cancelación. Los pods actualizados rechazan nuevos intentos de envío de lotes cancelados. Cada barrido de entrega actualizado cancela los comandos que sigan en cola, retenidos o aparcados y los contabiliza en `devicechain_commanddelivery_batch_cancel_commands_total{disposition="reconciled"}`. La cancelación no puede retirar un comando ya enviado.

## zh-CN

- **滚动升级期间取消批量命令。** 请等所有 command-delivery Pod 都升级到 v1.17 后，再依靠取消操作阻止重试。v1.16 Pod 仍可能在取消后将命令重新入队并再次发送。升级后的 Pod 会拒绝领取已取消批次中的命令。升级后的每轮投递扫描都会取消这些批次中仍处于排队、暂缓或停放状态的命令，并将数量计入 `devicechain_commanddelivery_batch_cancel_commands_total{disposition="reconciled"}`。取消操作无法撤回已发送的命令。
