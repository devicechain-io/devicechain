---
section: whats-new
---

## en

- **The startup probe has its own endpoint.** Every service now serves `/startupz` on the operations port (8083), and the chart's `startupProbe` targets it instead of `/readyz`. `/startupz` answers as `/readyz` does, except that a service can take its pod out of its Service endpoints for a while without failing its startup probe. A failed startup probe restarts the container, so such a hold must not count against it. No values change. During a rolling upgrade, old pods keep their old pod spec. If you probe services yourself, a startup check belongs on `/startupz` and a traffic check on `/readyz`.

## es

- **La sonda de arranque tiene su propio endpoint.** Cada servicio sirve ahora `/startupz` en el puerto de operaciones (8083), y el `startupProbe` del chart lo usa en lugar de `/readyz`. `/startupz` responde igual que `/readyz`, salvo que un servicio puede sacar su pod de los endpoints de su Service durante un tiempo sin que falle la sonda de arranque. Una sonda de arranque fallida reinicia el contenedor, así que esa retención no debe contar en su contra. No cambia ningún valor. Durante una actualización progresiva, los pods antiguos conservan su especificación de pod anterior. Si usted sondea los servicios por su cuenta, una comprobación de arranque va contra `/startupz` y una de tráfico contra `/readyz`.

## zh-CN

- **启动探针有了自己的端点。** 每个服务现在都在运维端口（8083）上提供 `/startupz`，chart 的 `startupProbe` 改为指向它，而不再指向 `/readyz`。`/startupz` 的应答与 `/readyz` 相同，区别在于服务可以暂时把自己的 Pod 移出 Service 端点，而不会导致启动探针失败。启动探针失败会重启容器，因此这种保持不能计入启动探针。没有任何配置值发生变化。滚动升级期间，旧 Pod 保留原来的 Pod 规格。如果您自行探测服务，启动检查应使用 `/startupz`，流量检查应使用 `/readyz`。
