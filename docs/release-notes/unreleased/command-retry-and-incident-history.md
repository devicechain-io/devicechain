---
section: whats-new
---

## en

- **A retried dashboard command is sent once.** When a command widget's send fails without an answer (a timeout or a dropped connection), sending the same command again reuses the first attempt's command token, so a command the platform already accepted is not queued a second time. `WidgetActions.sendCommand` in `@devicechain/dashboards` takes an optional fourth argument, `{ token }`, for hosts and widgets that retry; existing callers and implementations are unchanged.
- **Command review opens in every browser.** The confirm-before-send review is now the widget library's own dialog, so it opens in embedded browsers that lack the native dialog element. Focus stays inside it, Escape cancels, and focus returns to the control when it closes.
- **Command widgets keep the newest actual state.** A reading observed earlier but delivered late no longer replaces a newer one in the actual-state line.
- **Incident history reads more and recovers.** The alarm timeline and presence transitions widgets read up to 1,000 rows of a range instead of 100, and the board's Refresh button now reloads them after a failed read. The alarm timeline states that it shows only each alarm's latest cycle, so an earlier cycle of an alarm that was raised again is not shown.

## es

- **Un comando de panel reintentado se envía una sola vez.** Cuando el envío de un widget de comando falla sin respuesta (un tiempo de espera agotado o una conexión cortada), volver a enviar el mismo comando reutiliza el token del primer intento, de modo que un comando que la plataforma ya aceptó no se encola por segunda vez. `WidgetActions.sendCommand` en `@devicechain/dashboards` acepta un cuarto argumento opcional, `{ token }`, para hosts y widgets que reintentan; las llamadas e implementaciones existentes no cambian.
- **La revisión de comandos se abre en cualquier navegador.** La revisión de confirmar antes de enviar es ahora el diálogo propio de la biblioteca de widgets, así que se abre en navegadores integrados que no tienen el elemento de diálogo nativo. El foco permanece dentro, Escape cancela y el foco vuelve al control al cerrarse.
- **Los widgets de comando conservan el estado real más reciente.** Una lectura observada antes pero entregada tarde ya no sustituye a una más reciente en la línea de estado real.
- **El historial de incidentes lee más y se recupera.** Los widgets de cronología de alarmas y de transiciones de presencia leen hasta 1.000 filas de un intervalo en lugar de 100, y el botón Actualizar del panel ahora los vuelve a cargar tras una lectura fallida. La cronología de alarmas indica que solo muestra el último ciclo de cada alarma, así que no se muestra un ciclo anterior de una alarma que se volvió a activar.

## zh-CN

- **重试的仪表板命令只发送一次。** 当命令组件的发送失败且没有收到应答（超时或连接断开）时，再次发送相同的命令会复用第一次尝试的命令令牌，因此平台已接受的命令不会被再次排队。`@devicechain/dashboards` 中的 `WidgetActions.sendCommand` 新增可选的第四个参数 `{ token }`，供需要重试的宿主和组件使用；现有调用和实现无需更改。
- **命令确认对话框可在所有浏览器中打开。** 发送前确认现在使用组件库自己的对话框，因此在不支持原生对话框元素的嵌入式浏览器中也能打开。焦点保持在对话框内，按 Escape 取消，关闭后焦点返回到控件。
- **命令组件保留最新的实际状态。** 较早观测但较晚送达的读数不再覆盖实际状态行中较新的读数。
- **事件历史读取更多并可恢复。** 告警时间线和连接状态变化组件现在可读取某一时间范围内最多 1,000 行（原为 100 行），读取失败后，仪表板的“刷新”按钮现在会重新加载它们。告警时间线会说明它只显示每条告警的最新周期，因此再次触发的告警不会显示其更早的周期。
