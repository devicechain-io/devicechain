---
section: whats-new
order: 402
---

## en

- **Command recovery.** A stranded command is retried on an LwM2M wake only when both the recorded route and the device's current presence say LwM2M. Attempts without a recorded route stay `SENT` until they are settled or time out. The record shows which route DeviceChain chose, not what the device received.

## es

- **Recuperación de comandos.** Un comando pendiente se reintenta cuando el dispositivo se activa por LwM2M solo si tanto la ruta registrada como la presencia actual indican LwM2M. Los intentos sin ruta registrada permanecen en `SENT` hasta que se resuelven o se agota el tiempo de espera. El registro indica qué ruta eligió DeviceChain, no qué recibió el dispositivo.

## zh-CN

- **命令恢复。** 只有当记录的路由和设备当前的在线状态都指向 LwM2M 时，才会在设备通过 LwM2M 唤醒时重试滞留的命令。没有路由记录的尝试会保持 `SENT` 状态，直到得到处理结果或超时。记录只表明 DeviceChain 选择了哪条路由，而不表明设备实际收到了什么。
