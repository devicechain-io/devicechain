---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Device-state affinity relay recovery.** A source shard stops with `ProjectionRelaySourceDataLoss` if a record disappears before the relay checkpoints it. Only a recorded tenant erasure lets the relay move past the gap. Bucket acknowledgments preserve the replay position until the configured retention window ends, and the JetStream capacity check includes the bucket feeds and erasure ledger. For an external broker, run `dcctl broker permissions --instance-id <id> --device-state-affinity` to generate the affinity grants and see the required `max_payload`.

## es

- **Recuperación del retransmisor de afinidad del estado de dispositivos.** Una partición de origen se detiene con `ProjectionRelaySourceDataLoss` si desaparece un registro antes de que el retransmisor guarde su avance. Solo un borrado de inquilino registrado permite avanzar más allá del hueco. Las confirmaciones de las colas de destino conservan la posición de reproducción hasta que termina el período de retención configurado. La comprobación de capacidad de JetStream incluye los flujos de destino y el registro de borrados. Para un agente de mensajes externo, ejecuta `dcctl broker permissions --instance-id <id> --device-state-affinity` para generar los permisos de afinidad y consultar el valor requerido de `max_payload`.

## zh-CN

- **设备状态亲和性中继恢复。** 如果源记录在中继写入检查点之前消失，受影响的源分片将停止并触发 `ProjectionRelaySourceDataLoss`。中继仅在租户擦除记录能够证明删除时才会越过缺口。目标存储桶的确认操作会保留重放位置，直到配置的保留期限结束。JetStream 容量预检涵盖各存储桶的数据流和擦除台账。使用外部消息代理时，可运行 `dcctl broker permissions --instance-id <id> --device-state-affinity` 生成亲和性权限并查看所需的 `max_payload`。
