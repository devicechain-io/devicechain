---
section: whats-new
---

## en

- **Command delivery rejects inconsistent device identities.** When device management answers an identity lookup with a device token that was not requested, or the same token twice, command delivery refuses the whole answer instead of using part of it. This protects single and batch command submissions and the reconciliation of held commands from acting on inconsistent device information; the command is rejected or retried rather than sent to the wrong device.

## es

- **La entrega de comandos rechaza identidades de dispositivo incoherentes.** Cuando la gestión de dispositivos responde a una consulta de identidad con un token de dispositivo que no se pidió, o con el mismo token dos veces, la entrega de comandos rechaza toda la respuesta en lugar de usar una parte. Así, los envíos de comandos individuales y por lotes y la reconciliación de comandos retenidos no actúan sobre información de dispositivos incoherente: el comando se rechaza o se reintenta en lugar de enviarse al dispositivo equivocado.

## zh-CN

- **命令投递会拒绝不一致的设备身份。** 当设备管理对身份查询返回了未被请求的设备令牌，或同一令牌出现两次时，命令投递会拒绝整个应答，而不是使用其中一部分。这可防止单个和批量命令提交以及暂存命令的协调依据不一致的设备信息行事：命令会被拒绝或重试，而不会发送到错误的设备。
