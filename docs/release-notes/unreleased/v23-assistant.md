---
section: before-upgrade
---

## en

- **Console assistant (Preview, off).** A read-only assistant answers questions about devices, active alarms and drafted rules in a side panel of the console. Only the text of a question goes to the model provider; the tenant's data does not. It stays off until an operator sets `consoleAssistantPreview.enabled` and a tenant administrator turns it on under **Access → Sign-in security**; members with the permission then see an **Assistant** button in the top bar. Turning it on needs the new `ai:assistant-policy` permission, and asking needs `ai:assistant`. The external AI consent is separate and is also needed. Set `consoleAssistantPreview.enabled`, `assistantAllowedDestinations` and the new permissions only after every ai-inference and user-management pod has upgraded.
- **Model connections of the assistant.** The assistant reaches a model over HTTPS. A self-hosted model on a private address, or one without HTTPS, must have its address in `functionalAreas.ai-inference.config.assistantAllowedDestinations` (empty by default). Rule and solution drafting connect as before.
- **Limits of the assistant.** The members of one tenant can together ask it at most 100 questions a day, counted from 00:00 UTC. A question counts once it is accepted, even if the model cannot be reached or no answer comes back, and if the count cannot be kept the question is refused. For 30 days the platform keeps who asked, when and with what outcome, never the question or the answer. Known limit: members whose access is limited to some customers cannot use the assistant in this version.

## es

- **Asistente de la consola (vista previa, desactivado).** Un asistente de solo lectura responde preguntas sobre dispositivos, alarmas activas y reglas en borrador en un panel lateral de la consola. Al proveedor del modelo solo se envía el texto de la pregunta; los datos del tenant, no. Sigue desactivado hasta que un operador configura `consoleAssistantPreview.enabled` y un administrador del tenant lo activa en **Acceso → Seguridad de inicio de sesión**; los miembros con el permiso ven entonces un botón **Asistente** en la barra superior. Activarlo requiere el nuevo permiso `ai:assistant-policy`, y preguntar requiere `ai:assistant`. El consentimiento para IA externa es independiente y también hace falta. Configura `consoleAssistantPreview.enabled`, `assistantAllowedDestinations` y los nuevos permisos solo cuando se hayan actualizado todos los pods de ai-inference y user-management.
- **Conexiones del asistente a los modelos.** El asistente se conecta al modelo por HTTPS. Un modelo propio en una dirección privada, o sin HTTPS, debe tener su dirección en `functionalAreas.ai-inference.config.assistantAllowedDestinations` (vacío por defecto). La redacción de reglas y de soluciones se conecta como antes.
- **Límites del asistente.** Los miembros de un tenant pueden hacerle entre todos 100 preguntas al día como máximo, contadas desde las 00:00 UTC. Una pregunta cuenta en cuanto se acepta, aunque no se pueda contactar con el modelo o no llegue respuesta, y si no se puede llevar la cuenta, la pregunta se rechaza. La plataforma conserva durante 30 días quién preguntó, cuándo y con qué resultado, nunca la pregunta ni la respuesta. Limitación conocida: los miembros cuyo acceso está limitado a algunos clientes no pueden usar el asistente en esta versión.

## zh-CN

- **控制台助手（预览，默认关闭）。** 一个只读助手在控制台的侧边面板中回答有关设备、活动告警和草稿规则的问题。只有问题的文本会发送给模型提供方，租户的数据不会发送。在运维人员设置 `consoleAssistantPreview.enabled` 且租户管理员在**访问权限 → 登录安全**下将其开启之前，它保持关闭；开启后，拥有权限的成员会在顶部栏看到**助手**按钮。开启它需要新权限 `ai:assistant-policy`，提问需要 `ai:assistant`。外部 AI 同意是单独的设置，也必须具备。请在所有 ai-inference 和 user-management Pod 升级完毕后，再设置 `consoleAssistantPreview.enabled`、`assistantAllowedDestinations` 和新权限。
- **助手的模型连接。** 助手通过 HTTPS 连接模型。位于私有地址或不使用 HTTPS 的自托管模型，必须将其地址列入 `functionalAreas.ai-inference.config.assistantAllowedDestinations`（默认为空）。规则和解决方案起草的连接方式不变。
- **助手的限制。** 同一租户的所有成员每天合计最多可提问 100 次，从 00:00 UTC 开始计算。问题一旦被接受即计入次数，即使无法连接模型或没有收到回答；如果无法计数，问题会被拒绝。平台保留提问者、时间和结果 30 天，绝不保留问题或回答。已知限制：访问权限仅限于部分客户的成员在此版本中无法使用助手。
