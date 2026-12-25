---
section: before-upgrade
---

## en

- **Broker outages.** Services keep the existing reconnect buffer during interruptions shorter than one hour. After about an hour of continuous disconnection on the main or identity connection, the service closes that connection, discards pending messages and fails liveness. Kubernetes restarts the pod. External MQTT messages have a separate local queue limit of about an hour. Queue time can add to the outage. **Do not reuse a released tenant token until all v1.18 service pods have terminated**, including replicas on disconnected nodes. Those pods can still send old messages on reconnect.

## es

- **Caídas del broker.** Los servicios conservan el búfer de reconexión habitual durante interrupciones de menos de una hora. Si la conexión principal o la de identidad permanece interrumpida durante aproximadamente una hora, el servicio cierra esa conexión y descarta los mensajes pendientes. La sonda de vitalidad falla y Kubernetes reinicia el pod. Los mensajes de MQTT externo tienen un límite independiente de aproximadamente una hora en las colas locales. Esa espera puede sumarse al tiempo de desconexión. **No reutilices un token de inquilino liberado hasta que hayan terminado todos los pods de servicios de la versión 1.18**, incluidas las réplicas en nodos desconectados. Esos pods aún pueden enviar mensajes antiguos al reconectarse.

## zh-CN

- **消息代理中断。** 中断不足一小时期间，服务仍按原有方式使用重连缓冲区。主连接或身份验证连接连续断开约一小时后，服务会关闭该连接并丢弃其中尚未发送的消息。存活检查随即失败，Kubernetes 会重启 Pod。外部 MQTT 消息在本地队列中另有约一小时的等待上限。排队时间可能叠加在中断时长之上。**所有 v1.18 服务 Pod 终止之前，请勿复用已释放的租户令牌**，包括已断开连接的节点上的副本。这些 Pod 仍可能在重连时发送旧消息。
