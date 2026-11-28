---
section: before-upgrade
---

## en

- **The MCP server no longer routes its internal GraphQL calls through an environment proxy or follows redirects.** The MCP server's calls to the other areas' GraphQL endpoints, which carry the calling user's access token, now ignore `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` and go straight to the in-cluster service, as the platform's other internal clients already do. A redirect answered by one of those endpoints is reported as a failed call instead of being followed. If you set a proxy in the MCP server's environment, it no longer applies to this traffic; nothing else needs to change.

## es

- **El servidor MCP ya no envía sus llamadas GraphQL internas a través de un proxy del entorno ni sigue redirecciones.** Las llamadas del servidor MCP a los endpoints GraphQL de las demás áreas, que llevan el token de acceso del usuario que llama, ahora ignoran `HTTP_PROXY`, `HTTPS_PROXY` y `NO_PROXY` y van directamente al servicio dentro del clúster, como ya hacen los demás clientes internos de la plataforma. Una redirección respondida por uno de esos endpoints se informa como una llamada fallida en lugar de seguirse. Si configuraste un proxy en el entorno del servidor MCP, ya no se aplica a este tráfico; no es necesario cambiar nada más.

## zh-CN

- **MCP 服务器的内部 GraphQL 调用不再经过环境变量中的代理，也不再跟随重定向。** MCP 服务器对其他功能区 GraphQL 端点的调用携带调用用户的访问令牌，现在会忽略 `HTTP_PROXY`、`HTTPS_PROXY` 和 `NO_PROXY`，直接访问集群内的服务，与平台其他内部客户端的做法一致。这些端点返回的重定向会被报告为调用失败，而不会被跟随。如果你在 MCP 服务器的环境中设置了代理，它将不再作用于这类流量；无需其他改动。
