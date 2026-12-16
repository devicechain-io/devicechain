---
section: before-upgrade
---

## en

- **Command batch cancellation during a rolling upgrade.** Wait until all command-delivery pods run v1.17 before relying on cancellation to prevent retries. A v1.16 pod can still requeue and resend a command after cancellation. Upgraded pods refuse new claims for cancelled batches. For the first 24 hours after cancellation, their delivery sweeps cancel queued, held or parked commands in those batches only if no delivery was recorded. These cancellations count toward `devicechain_commanddelivery_batch_cancel_commands_total{disposition="reconciled"}`. Cancellation cannot recall a command already sent.

## es

- **Cancelación de lotes de comandos durante una actualización gradual.** Espere a que todos los pods de command-delivery ejecuten v1.17 antes de confiar en la cancelación para impedir reintentos. Un pod de v1.16 aún puede volver a poner en cola y reenviar un comando tras la cancelación. Los pods actualizados rechazan nuevas solicitudes para tomar comandos de lotes cancelados. Durante las primeras 24 horas tras la cancelación, sus barridos de entrega cancelan los comandos de esos lotes que sigan en cola, retenidos o aparcados solo si no consta su entrega. Estas cancelaciones se contabilizan en `devicechain_commanddelivery_batch_cancel_commands_total{disposition="reconciled"}`. La cancelación no puede retirar un comando ya enviado.

## zh-CN

- **滚动升级期间取消批量命令。** 请等所有 command-delivery Pod 都升级到 v1.17 后，再依靠取消操作阻止重试。v1.16 Pod 仍可能在取消后将命令重新入队并再次发送。升级后的 Pod 会拒绝领取已取消批次中的命令。在批次取消后的前 24 小时内，升级后的 Pod 在投递扫描时只会取消该批次中没有投递记录且仍处于排队、暂缓或停放状态的命令，并将数量计入 `devicechain_commanddelivery_batch_cancel_commands_total{disposition="reconciled"}`。取消操作无法撤回已发送的命令。
