---
section: whats-new
order: 720
---

## en

- **Broker outages.** Services keep the existing reconnect buffer during interruptions shorter than one hour. After about an hour of continuous disconnection on the main or identity connection, the service closes that connection, discards pending messages and fails liveness, and Kubernetes restarts the pod. External MQTT messages have a separate local queue limit of about an hour, which can add to the outage.

## es

- **Caídas del broker.** Los servicios conservan el búfer de reconexión habitual durante interrupciones de menos de una hora. Si la conexión principal o la de identidad permanece interrumpida durante aproximadamente una hora, el servicio cierra esa conexión y descarta los mensajes pendientes, la sonda de vitalidad falla y Kubernetes reinicia el pod. Los mensajes de MQTT externo tienen un límite independiente de aproximadamente una hora en las colas locales, que puede sumarse al tiempo de desconexión.

## zh-CN

- **消息代理中断。** 中断不足一小时期间，服务仍按原有方式使用重连缓冲区。主连接或身份验证连接连续断开约一小时后，服务会关闭该连接并丢弃其中尚未发送的消息，存活检查随即失败，Kubernetes 会重启 Pod。外部 MQTT 消息在本地队列中另有约一小时的等待上限，排队时间可能叠加在中断时长之上。
