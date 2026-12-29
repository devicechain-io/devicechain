---
section: before-upgrade
---

## en

- **JetStream storage.** The new `gateway-desired` stream reserves one Cold stream per replica (128 MiB by default, 16 MiB with `--compact`). Check the available reservation before upgrading a custom-sized broker. At 10,000 events/s with a 15-minute runway, the minimum volume rises from 22Gi to 23Gi, or from 25Gi to 26Gi with fail-closed MQTT.

## es

- **Almacenamiento de JetStream.** El nuevo flujo `gateway-desired` reserva por réplica el espacio de un flujo Cold (128 MiB por defecto, 16 MiB con `--compact`). Si has personalizado el tamaño del broker, comprueba el espacio disponible antes de actualizar. Con 10 000 eventos/s y un margen de 15 minutos, el volumen mínimo pasa de 22Gi a 23Gi, o de 25Gi a 26Gi con MQTT en modo de cierre ante fallos.

## zh-CN

- **JetStream 存储。** 新增的 `gateway-desired` 流为每个副本预留一个 Cold 流的空间（默认 128 MiB，使用 `--compact` 时为 16 MiB）。如果自定义了代理的存储容量，请在升级前检查可供预留的空间。按每秒 10,000 个事件和 15 分钟的缓冲时间计算，最小卷容量从 22Gi 增至 23Gi，启用 MQTT 故障关闭模式时从 25Gi 增至 26Gi。
