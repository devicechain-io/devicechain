---
section: before-upgrade
---

## en

- **Command recovery.** Upgraded pods retry a stranded command only on an LwM2M wake when the recorded route and current presence both indicate LwM2M. Attempts without a record stay `SENT` until settled or timed out. Older pods can still retry based on presence alone during rollout. The record shows which route DeviceChain chose. It cannot prove what the device received, especially when the device also subscribes over MQTT.

## es

- **Recuperación de comandos.** Los pods actualizados solo reintentan un comando pendiente cuando el dispositivo se activa por LwM2M y tanto la ruta registrada como la presencia actual indican LwM2M. Los intentos sin registro permanecen en `SENT` hasta que se resuelven o se agota el tiempo de espera. Durante la actualización, los pods antiguos aún pueden reintentar basándose solo en la presencia. El registro indica qué ruta eligió DeviceChain. No demuestra qué recibió el dispositivo, sobre todo si también está suscrito por MQTT.

## zh-CN

- **命令恢复。** 只有当记录的路由和当前在线状态都指向 LwM2M 时，升级后的 Pod 才会在设备通过 LwM2M 唤醒时重试滞留的命令。没有路由记录的尝试会保持 `SENT` 状态，直到收到处理结果或超时。滚动升级期间，旧版 Pod 仍可能仅根据当前在线状态重试。记录只表明 DeviceChain 选择了哪条路由，无法证明设备实际收到了什么，尤其是设备同时通过 MQTT 订阅时。
