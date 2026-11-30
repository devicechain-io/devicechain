---
section: whats-new
---

## en

- **The automation area checks, on its own, that the message broker refuses an anonymous client.** It holds no broker login, so its safety rests on the broker authenticating every client. At start and every 60 seconds it opens one connection to the broker that presents no credential of any kind, and closes it as soon as the broker answers.
  - **A broker that lets that connection in stops the area from starting**, with a log message saying to turn broker authentication on.
  - **If the broker starts letting it in later**, the automation pod leaves its Service endpoints (`/readyz` answers 503) and every intent mutation except `suspendIntent` and `retireIntent` is refused with the new code `BOUNDARY_NOT_HELD`. The pod is not restarted. Both clear once a later check is refused again. The same happens when a check cannot tell (for example, a TLS mismatch) or when no check has completed for three minutes.
  - A connection the network refuses before the broker answers, as an egress policy does, counts as refused.
  - Each check is counted in `devicechain_automation_broker_probe_total`, labelled by `result` (`open`, `refused`, `unreachable` or `inconclusive`). Any increase of `result="open"` means the broker admitted a client that presented nothing.

## es

- **El área de automatización comprueba por sí misma que el broker de mensajes rechaza a un cliente anónimo.** No tiene credencial de broker, así que su seguridad depende de que el broker autentique a todos los clientes. Al arrancar y cada 60 segundos abre una conexión con el broker que no presenta ninguna credencial, y la cierra en cuanto el broker responde.
  - **Si el broker acepta esa conexión, el área no arranca**, con un mensaje en el registro que indica activar la autenticación del broker.
  - **Si el broker empieza a aceptarla más tarde**, el pod de automatización sale de los endpoints de su Service (`/readyz` responde 503) y toda mutación de intenciones salvo `suspendIntent` y `retireIntent` se rechaza con el nuevo código `BOUNDARY_NOT_HELD`. El pod no se reinicia. Ambas cosas se levantan cuando una comprobación posterior vuelve a ser rechazada. Lo mismo ocurre cuando una comprobación no puede decidir (por ejemplo, una discrepancia de TLS) o cuando ninguna comprobación se ha completado en tres minutos.
  - Una conexión que la red rechaza antes de que el broker responda, como hace una política de salida, cuenta como rechazada.
  - Cada comprobación se cuenta en `devicechain_automation_broker_probe_total`, con la etiqueta `result` (`open`, `refused`, `unreachable` o `inconclusive`). Cualquier aumento de `result="open"` significa que el broker admitió a un cliente que no presentó nada.

## zh-CN

- **自动化区域会自行检查消息代理是否拒绝匿名客户端。** 该区域不持有消息代理登录凭据，因此它的安全性依赖于消息代理对每个客户端进行身份验证。它在启动时以及之后每 60 秒向消息代理打开一个不提供任何凭据的连接，并在消息代理作出答复后立即关闭。
  - **如果消息代理接受了该连接，该区域将不会启动**，并在日志中提示启用消息代理的身份验证。
  - **如果消息代理之后开始接受该连接**，自动化 Pod 会退出其 Service 端点（`/readyz` 返回 503），并且除 `suspendIntent` 和 `retireIntent` 之外的所有意图变更都会以新代码 `BOUNDARY_NOT_HELD` 被拒绝。Pod 不会被重启。当之后的某次检查再次被拒绝时，这两种状态都会解除。当检查无法作出判断（例如 TLS 不匹配）或三分钟内没有任何检查完成时，也会出现同样的情况。
  - 在消息代理作出答复之前就被网络拒绝的连接（出站策略即是如此）视为被拒绝。
  - 每次检查都会计入 `devicechain_automation_broker_probe_total`，并带有 `result` 标签（`open`、`refused`、`unreachable` 或 `inconclusive`）。`result="open"` 的任何增长都表示消息代理接纳了一个未提供任何凭据的客户端。
