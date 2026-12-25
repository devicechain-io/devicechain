---
section: before-upgrade
---

## en

- **Lost command responses.** Updated command delivery pods verify the responding device and dispatch nonce before marking a command as failed. Responses without a nonce, and v1.18 responses whose nonce was cut off by truncation, remain visible in dead letters and leave the command unchanged. Until all v1.18 consumers stop, an old pod can still mark a later dispatch as failed using the command token alone.

## es

- **Respuestas de comandos perdidas.** Los pods actualizados del servicio de entrega de comandos comprueban el dispositivo y el identificador único del envío antes de marcar un comando como fallido. Las respuestas sin identificador, y las de v1.18 cuyo identificador se perdió al truncarlas, quedan en la cola de mensajes no entregados sin modificar el comando. Mientras haya consumidores de v1.18, un pod antiguo aún puede marcar un envío posterior como fallido basándose solo en el token del comando.

## zh-CN

- **丢失的命令响应。** 更新后的命令投递服务会先核对响应设备和本次下发的随机标识，再将命令标记为失败。缺少标识的响应，以及 v1.18 中因截断而丢失标识的响应，仍可在死信中查看，命令状态保持不变。在所有 v1.18 消费者停止运行之前，旧版 Pod 仍可能仅凭命令令牌将后续下发的命令标记为失败。
