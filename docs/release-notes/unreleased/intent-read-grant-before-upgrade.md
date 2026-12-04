---
section: before-upgrade
---

## en

- **Grant `intent:read` to the roles and agents that read intents.** No built-in role carries `intent:read`, and neither does the read-only baseline every member receives; tenant administrators holding `*` already satisfy it. In v1.12 it is also required to read `Intent.status`, including in the response of an intent mutation, so a role that holds only `intent:write` can publish an intent but cannot select `status` on the result. Before or right after upgrading, add `intent:read` to the custom roles of people and tools that read intents, such as dashboards and `dcctl intent list`. For AI assistants over MCP, the intent tools need two things: the client's consent must include the new `intents` scope, which is separate from `read-only`, and the signed-in user must hold tenant-wide `intent:read`. Existing MCP clients keep their current scopes and do not gain `intents` on their own, so they must be authorized again to use these tools. The authority is already known to v1.11 user-management pods, so granting it does not have to wait for the rollout to finish.

## es

- **Concede `intent:read` a los roles y agentes que leen intenciones.** Ningún rol integrado incluye `intent:read`, ni tampoco la base de solo lectura que recibe cada miembro; los administradores del tenant con `*` ya lo cumplen. En v1.12 también es necesario para leer `Intent.status`, incluso en la respuesta de una mutación de intención, de modo que un rol que solo tiene `intent:write` puede publicar una intención pero no puede seleccionar `status` en el resultado. Antes de actualizar o justo después, añade `intent:read` a los roles personalizados de las personas y herramientas que leen intenciones, como los paneles y `dcctl intent list`. Para los asistentes de IA a través de MCP, las herramientas de intenciones necesitan dos cosas: el consentimiento del cliente debe incluir el nuevo ámbito `intents`, distinto de `read-only`, y el usuario autenticado debe tener `intent:read` en todo el tenant. Los clientes MCP existentes conservan sus ámbitos actuales y no obtienen `intents` por sí solos, por lo que deben autorizarse de nuevo para usar estas herramientas. Los pods de user-management de v1.11 ya conocen la autoridad, así que concederla no tiene que esperar a que termine el despliegue.

## zh-CN

- **为读取意图的角色和智能体授予 `intent:read`。** 没有任何内置角色包含 `intent:read`，每位成员默认获得的只读基线也不包含它；持有 `*` 的租户管理员已满足该要求。在 v1.12 中，读取 `Intent.status`（包括意图变更操作的响应）同样需要它，因此只持有 `intent:write` 的角色可以发布意图，但无法在结果中选取 `status`。请在升级前或升级后立即为读取意图的人员和工具（例如仪表板和 `dcctl intent list`）所使用的自定义角色添加 `intent:read`。对于通过 MCP 连接的 AI 助手，意图工具需要两项条件：客户端的授权同意必须包含新的 `intents` 范围（它独立于 `read-only`），并且已登录用户必须持有租户范围的 `intent:read`。现有 MCP 客户端保留其当前范围，不会自动获得 `intents`，因此必须重新授权才能使用这些工具。v1.11 的 user-management Pod 已识别该权限，因此授予它无需等待滚动升级完成。
