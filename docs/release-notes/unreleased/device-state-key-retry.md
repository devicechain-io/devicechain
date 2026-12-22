---
section: whats-new
---

## en

- **Device-state retries when a row disappears.** When another replica deletes the device-state row before it can be locked, device-state retries in the same processing attempt. This lets ownership changes and deletions finish without waiting for the message to be delivered again in this case.

## es

- **Device-state reintenta la operación si desaparece una fila.** Si otra réplica elimina la fila de estado del dispositivo antes de que se pueda bloquear, device-state vuelve a intentarlo durante el mismo procesamiento. Así, los cambios de titularidad y las eliminaciones pueden completarse sin esperar a que se vuelva a entregar el mensaje.

## zh-CN

- **device-state 会对并发删除导致的冲突重试。** 如果其他副本在状态记录加锁前将其删除，device-state 会在同一次处理中重试。因此，归属变更和删除可以在这次处理中完成，无需等待消息重新投递。
