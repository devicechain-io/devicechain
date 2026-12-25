---
section: whats-new
---

## en

- **Events behind a tenant write fence.** Event persistence holds events unacknowledged while the tenant is active or its lifecycle cannot be verified. `EventPersistenceFenceConflict` alerts operators to investigate. Confirmed purges and definite tenant absence still settle queued events as erased.

## es

- **Eventos sujetos al bloqueo de escritura de un inquilino.** La persistencia retiene los eventos sin confirmarlos mientras el inquilino esté activo o no se pueda verificar su estado. La alerta `EventPersistenceFenceConflict` avisa al operador para que investigue. Los eventos en cola se siguen dando por borrados cuando se confirma la purga o se constata que el inquilino no existe.

## zh-CN

- **租户写入屏障后的事件。** 租户处于活跃状态或无法核实其状态时，事件持久化服务会保留事件并暂不确认投递。`EventPersistenceFenceConflict` 会通知运维人员排查。确认租户正在清除或确定租户不存在时，仍会按已清除处理排队的事件。
