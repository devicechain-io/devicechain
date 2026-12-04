---
section: whats-new
---

## en

MQTT 5 Preview accepts connections only while the event-sources workers for its QoS 1 queues are healthy. An accepted publish stays queued until a worker writes it to the platform stream or records a terminal decision. Preview remains off by default.

## es

La versión preliminar de MQTT 5 solo acepta conexiones mientras estén operativos los procesos de event-sources que atienden sus colas QoS 1. Cada publicación aceptada permanece en su cola hasta que uno de esos procesos la escribe en el flujo de la plataforma o registra una decisión definitiva. La versión preliminar sigue desactivada de forma predeterminada.

## zh-CN

只有当负责 QoS 1 队列的 event-sources 工作进程处于健康状态时，MQTT 5 预览版才接受连接。已接收的发布消息会保留在队列中，直到工作进程将其写入平台数据流或记录最终处理决定。预览版仍默认关闭。
