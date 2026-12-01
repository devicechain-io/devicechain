---
section: whats-new
---

## en

- **An API explorer in the console.** **Connect → API Explorer** runs a GraphQL query or mutation against one area with your own sign-in, and an operator area with the operator's. Suggestions and checks come from the published schema each console release ships with, so the explorer works with introspection left off: it never asks a server for its schema, and a document that is not a single valid query or mutation for the chosen area is not sent. See the [API explorer](../user-guide/api-explorer.md) chapter.
- **`@devicechain/client` reaches the event-management admin API.** `AREAS` and the `Area` type now include `event-management/admin`, so `gql('event-management/admin', …)` calls it with the identity token.

## es

- **Un explorador de API en la consola.** **Conectar → Explorador de API** ejecuta una consulta o mutación GraphQL contra un área con tu propia sesión, y un área de operador con la del operador. Las sugerencias y comprobaciones provienen del esquema publicado con cada versión de la consola, así que el explorador funciona con la introspección desactivada: nunca pide su esquema a un servidor, y un documento que no sea una única consulta o mutación válida para el área elegida no se envía. Consulta el capítulo [Explorador de API](../user-guide/api-explorer.md).
- **`@devicechain/client` alcanza la API de administración de event-management.** `AREAS` y el tipo `Area` ahora incluyen `event-management/admin`, así que `gql('event-management/admin', …)` la llama con el token de identidad.

## zh-CN

- **控制台中的 API 浏览器。** **连接 → API 浏览器**以你自己的登录身份对某个区域运行 GraphQL 查询或变更，运维区域则使用运维人员的登录。建议和检查来自每个控制台版本自带的已发布模式，因此在关闭自省的情况下也能使用：它从不向服务器请求模式，对于所选区域不是单个有效查询或变更的文档不会被发送。请参阅 [API 浏览器](../user-guide/api-explorer.md)一章。
- **`@devicechain/client` 可访问 event-management 管理 API。** `AREAS` 和 `Area` 类型现在包含 `event-management/admin`，因此 `gql('event-management/admin', …)` 会使用身份令牌调用它。
