---
section: whats-new
---

## en

- **JetStream storage for configuration through a gateway.** `gatewayConfigPreview.enabled` adds the `gateway-desired` stream, which reserves one Cold stream per replica (128 MiB by default, 16 MiB with `--compact`). While the setting is off, the stream is not created and the broker needs no more storage than in v2.1. Before you turn it on, check the size of the broker volume. At 10,000 events/s with a 15-minute runway, the minimum rises from 22Gi to 23Gi, or from 25Gi to 26Gi with fail-closed MQTT. If you turn it off again, the stream and its reservation stay.

## es

- **Almacenamiento de JetStream para la configuración a través de una pasarela.** `gatewayConfigPreview.enabled` añade el flujo `gateway-desired`, que reserva por réplica el espacio de un flujo Cold (128 MiB por defecto, 16 MiB con `--compact`). Mientras el ajuste está desactivado, el flujo no se crea y el broker no necesita más almacenamiento que en v2.1. Antes de activarlo, comprueba el tamaño del volumen del broker. Con 10 000 eventos/s y un margen de 15 minutos, el mínimo pasa de 22Gi a 23Gi, o de 25Gi a 26Gi con MQTT en modo de cierre ante fallos. Si lo desactivas de nuevo, el flujo y su reserva permanecen.

## zh-CN

- **经网关下发配置所需的 JetStream 存储。** `gatewayConfigPreview.enabled` 会新增 `gateway-desired` 流，它为每个副本预留一个 Cold 流的空间（默认 128 MiB，使用 `--compact` 时为 16 MiB）。该设置关闭时不会创建此流，代理所需的存储与 v2.1 相同。启用之前，请检查代理卷的大小。按每秒 10,000 个事件和 15 分钟的缓冲时间计算，最小卷容量从 22Gi 增至 23Gi，启用 MQTT 故障关闭模式时从 25Gi 增至 26Gi。再次关闭后，该流及其预留会保留。
