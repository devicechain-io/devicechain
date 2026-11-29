---
section: whats-new
---

## en

- **A startup endpoint that ignores readiness holds.** Every service now serves `/startupz` on the operations port (8083). It answers as `/readyz` does, except that a service can take its pod out of its Service endpoints for a while without failing `/startupz`. A failed startup probe restarts the container, so a startup probe that read such a hold would turn it into a restart loop. The chart points the startup probe at `/startupz` only for an area that takes these holds. No shipped area does yet, so every rendered pod spec is unchanged, and no values change.

## es

- **Un endpoint de arranque que ignora las retenciones de disponibilidad.** Cada servicio sirve ahora `/startupz` en el puerto de operaciones (8083). Responde igual que `/readyz`, salvo que un servicio puede sacar su pod de los endpoints de su Service durante un tiempo sin que falle `/startupz`. Una sonda de arranque fallida reinicia el contenedor, así que una sonda de arranque que leyera esa retención la convertiría en un bucle de reinicios. El chart dirige la sonda de arranque a `/startupz` solo para un área que use estas retenciones. Ninguna área incluida lo hace todavía, así que todas las especificaciones de pod generadas quedan iguales, y no cambia ningún valor.

## zh-CN

- **忽略就绪保持的启动端点。** 每个服务现在都在运维端口（8083）上提供 `/startupz`。它的应答与 `/readyz` 相同，区别在于服务可以暂时把自己的 Pod 移出 Service 端点，而不会导致 `/startupz` 失败。启动探针失败会重启容器，因此读取这种保持的启动探针会把它变成重启循环。chart 只为使用这种保持的区域把启动探针指向 `/startupz`。目前没有任何已发布的区域这样做，因此渲染出的所有 Pod 规格都保持不变，也没有任何配置值发生变化。
