---
section: whats-new
---

## en

- **`dcctl backup` rides out a consumer leader election on a clustered broker.** On a clustered broker, the broker answers a stream export by asking each of the stream's consumers for its state, and gives up after two seconds if a consumer has no reachable leader, for example while its leader is re-elected during a broker pod roll. `dcctl backup` used to fail outright with `snapshot status: 500 failed to get consumer state`. It now asks again for up to ten seconds, and only while nothing of that stream's archive has been written. The same retry covers the clustered broker's `stream assignment not present in clustered mode` refusal, which a restored stream can give for a moment before its assignment attaches. Any other refusal, or one that comes after archive bytes, still fails the backup, and a snapshot attempt already under way can run longer than ten seconds.

## es

- **`dcctl backup` soporta la elección de líder de un consumidor en un bróker en clúster.** En un bróker en clúster, el bróker atiende la exportación de un stream pidiendo su estado a cada uno de los consumidores del stream, y desiste a los dos segundos si un consumidor no tiene un líder alcanzable, por ejemplo mientras se vuelve a elegir su líder durante el reinicio escalonado de los pods del bróker. Antes `dcctl backup` fallaba directamente con `snapshot status: 500 failed to get consumer state`. Ahora lo vuelve a pedir durante un máximo de diez segundos, y solo mientras no se haya escrito nada del archivo de ese stream. El mismo reintento cubre el rechazo `stream assignment not present in clustered mode` del bróker en clúster, que un stream restaurado puede dar un momento antes de que se asocie su asignación. Cualquier otro rechazo, o uno que llegue después de escribir bytes del archivo, sigue haciendo fallar la copia de seguridad, y un intento de instantánea que ya está en curso puede durar más de diez segundos.

## zh-CN

- **`dcctl backup` 可以挺过集群代理上的消费者领导者选举。** 在集群代理上，代理导出一个流时会向该流的每个消费者询问其状态；如果某个消费者在两秒内没有可达的领导者（例如在代理 Pod 滚动重启期间其领导者正在重新选举），代理就会放弃。此前 `dcctl backup` 会直接失败并报告 `snapshot status: 500 failed to get consumer state`。现在它会在最多十秒内重新请求，且仅在该流的归档尚未写入任何内容时才会这样做。同样的重试也适用于集群代理的 `stream assignment not present in clustered mode` 拒绝，已恢复的流在其分配尚未挂接的短暂时间内可能给出该拒绝。任何其他拒绝，或在已写入归档字节之后才出现的拒绝，仍会使备份失败，并且已经开始的快照尝试可能运行超过十秒。
