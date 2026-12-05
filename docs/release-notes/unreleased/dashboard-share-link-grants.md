---
section: whats-new
---

## en

- **Public dashboard link grants.** Dashboard-management adds authenticated GraphQL operations for issuing, listing and revoking links. They are off by default. After all user-management and dashboard-management replicas have upgraded, operators can set `DC_DASHBOARD_SHARE_LINK_TENANTS` to the same list of opted-in tenants on all replicas of both services and provide the same base64-encoded 32-byte `DC_DASHBOARD_SHARE_LINK_KEY` to every dashboard-management replica. An unscoped tenant administrator with `dashboard:share-link` can issue a grant pinned to an active published version and an existing customer share. Grants expire after 24 hours by default, with a maximum of seven days. Anonymous dashboard viewing will arrive in a later slice.

## es

- **Permisos de enlace público para paneles.** Dashboard-management incorpora operaciones GraphQL autenticadas para emitir, enumerar y revocar enlaces. Están desactivadas de forma predeterminada. Una vez actualizadas todas las réplicas de user-management y dashboard-management, los operadores pueden configurar la misma lista de tenants habilitados mediante `DC_DASHBOARD_SHARE_LINK_TENANTS` en todas las réplicas de ambos servicios y proporcionar la misma clave `DC_DASHBOARD_SHARE_LINK_KEY` de 32 bytes codificada en base64 a todas las réplicas de dashboard-management. Un administrador del tenant sin restricciones de ámbito y con `dashboard:share-link` puede emitir un permiso vinculado a una versión publicada activa y a un cliente con el que ya se comparte el panel. Los permisos caducan a las 24 horas de forma predeterminada, con un máximo de siete días. La visualización anónima de paneles llegará en una fase posterior.

## zh-CN

- **仪表板公开链接授权。** Dashboard-management 新增经过身份验证的 GraphQL 操作，用于签发、列出和撤销链接。这些操作默认关闭。升级所有 user-management 和 dashboard-management 副本后，运维人员可在两个服务的所有副本上通过 `DC_DASHBOARD_SHARE_LINK_TENANTS` 设置相同的启用租户列表，并为每个 dashboard-management 副本提供相同的 `DC_DASHBOARD_SHARE_LINK_KEY`，即以 base64 编码的 32 字节密钥。拥有 `dashboard:share-link` 权限且未受范围限制的租户管理员可以签发授权，绑定到当前生效的已发布版本和已共享此仪表板的客户。授权默认在 24 小时后到期，最长为七天。匿名查看仪表板将在后续阶段推出。
