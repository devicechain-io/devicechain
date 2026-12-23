---
section: whats-new
---

## en

- **Small database pools.** Concurrent device-management jobs now reuse the connection that holds each job's lock. This prevents alarm delivery and other background work from stalling when two jobs start together with only two connections available. A job may still hold its connection while it waits for the broker.

## es

- **Grupos pequeños de conexiones a la base de datos.** Las tareas simultáneas de gestión de dispositivos ahora reutilizan la conexión que mantiene el bloqueo de cada tarea. Así se evita que la entrega de alarmas y otras tareas en segundo plano se detengan cuando dos tareas se inician a la vez y solo hay dos conexiones disponibles. Una tarea aún puede conservar su conexión mientras espera al broker.

## zh-CN

- **小型数据库连接池。** 设备管理服务的并发任务现在会复用各自持有锁的连接。即使只有两个可用连接，两个任务同时启动也不会再导致告警投递和其他后台工作停滞。任务在等待消息代理时仍可能占用其连接。
