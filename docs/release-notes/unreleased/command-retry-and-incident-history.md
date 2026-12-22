---
section: whats-new
---

## en

- **Dashboard command retries reuse the submission token.** If a send gets no answer, the widget reuses the token when you retry the same device, command and payload. Custom hosts must pass the token from the optional fourth argument (`{ token }`) of `WidgetActions.sendCommand` in `@devicechain/dashboards` to the server so it can recognize an already accepted submission.
- **The command review uses the widget library’s dialog.** The confirm-before-send review no longer depends on the browser’s native dialog element. Focus stays inside it, Escape cancels, and focus returns to the control when it closes.
- **Command widgets keep the newest actual state.** A reading observed earlier but delivered late no longer replaces a newer one in the actual-state line.
- **Incident history reads more and recovers.** The alarm timeline and presence transitions widgets read up to 1,000 rows of a range instead of 100, and the board's Refresh button now reloads them after a failed read. The alarm timeline states that it shows only each alarm's latest cycle, so an earlier cycle of an alarm that was raised again is not shown.

## es

- **Los reintentos de comandos de panel reutilizan el token del envío.** Si un envío queda sin respuesta, el widget reutiliza el token al reintentar con el mismo dispositivo, comando y contenido. Las aplicaciones personalizadas deben pasar al servidor el token del cuarto argumento opcional (`{ token }`) de `WidgetActions.sendCommand` en `@devicechain/dashboards` para que pueda reconocer un envío ya aceptado.
- **La revisión de comandos usa el diálogo de la biblioteca de widgets.** La confirmación antes de enviar ya no depende del elemento de diálogo nativo del navegador. El foco permanece dentro, Escape cancela y el foco vuelve al control al cerrarse.
- **Los widgets de comando conservan el estado real más reciente.** Una lectura observada antes pero entregada tarde ya no sustituye a una más reciente en la línea de estado real.
- **El historial de incidentes lee más y se recupera.** Los widgets de cronología de alarmas y de transiciones de presencia leen hasta 1.000 filas de un intervalo en lugar de 100, y el botón Actualizar del panel ahora los vuelve a cargar tras una lectura fallida. La cronología de alarmas indica que solo muestra el último ciclo de cada alarma, así que no se muestra un ciclo anterior de una alarma que se volvió a activar.

## zh-CN

- **重试仪表板命令时会复用提交令牌。** 如果发送后没有收到应答，针对同一设备以相同命令和载荷重试时，组件会复用令牌。自定义宿主必须将 `@devicechain/dashboards` 中 `WidgetActions.sendCommand` 的可选第四个参数（`{ token }`）中的令牌转发给服务器，以便服务器识别已接受的提交。
- **命令确认使用组件库的对话框。** 发送前确认不再依赖浏览器的原生对话框元素。焦点保持在对话框内，按 Escape 取消，关闭后焦点返回到控件。
- **命令组件保留最新的实际状态。** 较早观测但较晚送达的读数不再覆盖实际状态行中较新的读数。
- **事件历史读取更多并可恢复。** 告警时间线和连接状态变化组件现在可读取某一时间范围内最多 1,000 行（原为 100 行），读取失败后，仪表板的“刷新”按钮现在会重新加载它们。告警时间线会说明它只显示每条告警的最新周期，因此再次触发的告警不会显示其更早的周期。
