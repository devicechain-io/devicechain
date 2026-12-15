---
section: before-upgrade
---

## en

- **Check MCP URL ports before upgrading.** If `resourceUrl` or `issuerUrl` specifies a port, it must be between 1 and 65535 for MCP to start. MCP now rejects stored proposals without a token, lookups that return a different token, and incomplete proposal pages. The configuration counts tool preserves resolver errors and only reports an older automation version when schema validation rejects the field.

## es

- **Revise los puertos de las URL de MCP antes de actualizar.** Si `resourceUrl` o `issuerUrl` especifica un puerto, debe estar entre 1 y 65535 para que MCP se inicie. MCP ahora rechaza las propuestas guardadas sin token, las consultas que devuelven un token distinto y las páginas de propuestas incompletas. La herramienta de recuentos de configuración conserva los errores de resolución y solo indica que la versión de automatización es anterior cuando la validación del esquema rechaza el campo.

## zh-CN

- **升级前请检查 MCP URL 的端口。** 如果 `resourceUrl` 或 `issuerUrl` 指定了端口，端口号必须在 1 到 65535 之间，MCP 才能启动。MCP 现在会拒绝缺少令牌的已存储提案、返回令牌与请求不符的查询结果以及不完整的提案分页数据。配置计数工具会保留解析器错误，仅在架构验证拒绝该字段时才提示自动化服务版本过旧。
