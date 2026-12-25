---
section: whats-new
order: 176
---

## en

- **Dashboard commands are not sent twice.** Send stays disabled while a widget waits for a reply, and the second click of a double-click is ignored. If a reply is lost, a retry with the same device, command and payload reuses the submission token, so the server recognizes it. A custom host must pass on the `{ token }` it receives in the optional fourth argument of `WidgetActions.sendCommand` in `@devicechain/dashboards`.
- **Command widgets keep the newest actual state.** A reading that is observed earlier but delivered late no longer replaces a newer one.

## es

- **Los comandos de los paneles no se envían dos veces.** El botón Enviar permanece deshabilitado mientras el widget espera la respuesta, y se ignora el segundo clic de un doble clic. Si se pierde la respuesta, un reintento con el mismo dispositivo, comando y contenido reutiliza el token de envío para que el servidor lo reconozca. Una aplicación personalizada debe transmitir el `{ token }` que recibe en el cuarto argumento opcional de `WidgetActions.sendCommand`, en `@devicechain/dashboards`.
- **Los widgets de comando conservan el estado real más reciente.** Una lectura observada antes pero entregada tarde ya no sustituye a una más reciente.

## zh-CN

- **仪表板命令不会重复发送。** 组件等待回复期间，发送按钮会保持禁用，并忽略双击中的第二次点击。如果回复丢失，用相同的设备、命令和负载重试会沿用提交令牌，服务器因此能够识别。自定义宿主必须转发 `@devicechain/dashboards` 中 `WidgetActions.sendCommand` 可选的第四个参数所带的 `{ token }`。
- **命令组件保留最新的实际状态。** 较早观测但较晚送达的读数不再覆盖较新的读数。
