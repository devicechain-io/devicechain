---
section: before-upgrade
---

## en

- **Shutdown settings.** Services now reject `infrastructure.shutdown.drainSeconds` at startup if it overflows the timer or exceeds half of `terminationGracePeriodSeconds`, even for very large values. The defaults are unchanged.
- **Stream migration.** If the broker loses the reply to a stream creation request, a migration retry now rejects a replacement with a conflicting first sequence or subject list. Check the expected values in the error before retrying.

## es

- **Configuración del apagado.** Al arrancar, los servicios rechazan `infrastructure.shutdown.drainSeconds` si supera el límite del temporizador o la mitad de `terminationGracePeriodSeconds`, incluso con valores muy grandes. Los valores predeterminados no cambian.
- **Migración de flujos.** Si se pierde la respuesta del intermediario a una solicitud de creación de un flujo, al reintentar la migración se rechaza el flujo de reemplazo si la secuencia inicial o la lista de asuntos no coincide. Revise los valores esperados en el mensaje de error antes de volver a intentarlo.

## zh-CN

- **关停设置。** 服务启动时会拒绝超出计时器范围或超过 `terminationGracePeriodSeconds` 一半的 `infrastructure.shutdown.drainSeconds`，即使数值极大也会执行此检查。默认值保持不变。
- **流迁移。** 如果创建流时消息代理的响应丢失，重试迁移时会拒绝起始序列号或主题列表不符的替代流。请先核对错误消息中的预期值，再重试。
