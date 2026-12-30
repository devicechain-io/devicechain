---
section: before-upgrade
---

## en

- **Console assistant (Preview, off).** This release prepares a read-only assistant that answers questions in the console. Only the text of a question goes to the model provider; the tenant's data does not. It stays off until an operator sets `consoleAssistantPreview.enabled` and a tenant administrator turns it on. Turning it on needs the new `ai:assistant-policy` permission, and asking needs `ai:assistant`. The external AI consent is separate and is also needed. Set `consoleAssistantPreview.enabled`, `assistantAllowedDestinations` and the new permissions only after every ai-inference and user-management pod has upgraded.
- **Model connections of the assistant.** The assistant reaches a model over HTTPS. A self-hosted model on a private address, or one without HTTPS, must have its address in `functionalAreas.ai-inference.config.assistantAllowedDestinations` (empty by default). Rule and solution drafting connect as before.

## es

- **Asistente de la consola (vista previa, desactivado).** Esta versión prepara un asistente de solo lectura que responde preguntas en la consola. Al proveedor del modelo solo se envía el texto de la pregunta; los datos del tenant, no. Sigue desactivado hasta que un operador configura `consoleAssistantPreview.enabled` y un administrador del tenant lo activa. Activarlo requiere el nuevo permiso `ai:assistant-policy`, y preguntar requiere `ai:assistant`. El consentimiento para IA externa es independiente y también hace falta. Configura `consoleAssistantPreview.enabled`, `assistantAllowedDestinations` y los nuevos permisos solo cuando se hayan actualizado todos los pods de ai-inference y user-management.
- **Conexiones del asistente a los modelos.** El asistente se conecta al modelo por HTTPS. Un modelo propio en una dirección privada, o sin HTTPS, debe tener su dirección en `functionalAreas.ai-inference.config.assistantAllowedDestinations` (vacío por defecto). La redacción de reglas y de soluciones se conecta como antes.

## zh-CN

- **控制台助手（预览，默认关闭）。** 本版本为一个只读助手做好准备，它在控制台中回答问题。只有问题的文本会发送给模型提供方，租户的数据不会发送。在运维人员设置 `consoleAssistantPreview.enabled` 且租户管理员将其开启之前，它保持关闭。开启它需要新权限 `ai:assistant-policy`，提问需要 `ai:assistant`。外部 AI 同意是单独的设置，也必须具备。请在所有 ai-inference 和 user-management Pod 升级完毕后，再设置 `consoleAssistantPreview.enabled`、`assistantAllowedDestinations` 和新权限。
- **助手的模型连接。** 助手通过 HTTPS 连接模型。位于私有地址或不使用 HTTPS 的自托管模型，必须将其地址列入 `functionalAreas.ai-inference.config.assistantAllowedDestinations`（默认为空）。规则和解决方案起草的连接方式不变。
