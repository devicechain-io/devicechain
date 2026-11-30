---
section: whats-new
---

## en

- **The installer's cluster checks no longer pile up kubeconfig loads.** If reading the kubeconfig, or a file it names, stalls (for example on an unavailable network share), pressing Recheck used to start another stuck read each time. Now only one load runs at a time: while a previous one is still running, the cluster checks report UNKNOWN straight away with "a previous kubeconfig load is still running", and load again on the first Recheck after it returns.

## es

- **Las comprobaciones de clúster del instalador ya no acumulan cargas del kubeconfig.** Si la lectura del kubeconfig, o de un archivo que nombra, se bloquea (por ejemplo en un recurso de red no disponible), cada pulsación de Recheck iniciaba otra lectura bloqueada. Ahora solo se ejecuta una carga a la vez: mientras una anterior sigue en curso, las comprobaciones de clúster informan UNKNOWN de inmediato con "a previous kubeconfig load is still running", y vuelven a cargar en el primer Recheck después de que termine.

## zh-CN

- **安装程序的集群检查不再累积 kubeconfig 加载。** 如果读取 kubeconfig 或其引用的文件发生停滞（例如网络共享不可用），每次点击 Recheck 都会再启动一次卡住的读取。现在同一时间只运行一次加载：上一次仍在运行时，集群检查会立即报告 UNKNOWN，并显示 "a previous kubeconfig load is still running"，待其返回后的第一次 Recheck 会重新加载。
