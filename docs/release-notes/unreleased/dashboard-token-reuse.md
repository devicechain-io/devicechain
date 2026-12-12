---
section: whats-new
---

## en

- **Dashboard token reuse.** If a dashboard is deleted and its token reused, a pending viewer request can no longer show a historical version of the new dashboard, and a pending deletion leaves the new dashboard intact. Deletion also waits for any publication holding the dashboard lock. These protections apply to reads and deletions handled by updated pods during a rolling upgrade.

## es

- **Reutilización de tokens de paneles.** Si se elimina un panel y se reutiliza su token, una consulta pendiente del visor ya no puede mostrar una versión histórica del nuevo panel y una eliminación pendiente deja intacto el nuevo panel. La eliminación también espera a que termine la publicación que mantiene bloqueado el panel. Durante una actualización gradual, estas protecciones se aplican a las consultas y eliminaciones que procesan los pods actualizados.

## zh-CN

- **复用仪表板令牌。** 删除仪表板并复用其令牌后，尚未完成的查看请求不会再显示新仪表板的历史版本，尚未完成的删除操作也不会删除新仪表板。如果发布操作已锁定仪表板，删除操作会等待发布完成。滚动升级期间，这些保护措施适用于由新版 Pod 处理的读取和删除请求。
