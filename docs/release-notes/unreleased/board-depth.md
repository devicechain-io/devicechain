---
section: whats-new
order: 154
---

## en

- **Depth for dashboards.** In the dashboard editor, choose **Depth** under **Board look** to add layered shadows or a glass finish. A panel rises only when it shows an alarm or a threshold reading at severity `major` or `critical`. Create a new public link to show the look on a dashboard you already shared.
- **Clearing Depth or a broadcast through the API.** `canvas.depth` and `broadcast` are kept when you replace a draft. To remove one, send `clearSettings` with `CANVAS_DEPTH`, `BROADCAST` or both, and the draft's current `expectedUpdatedAt`. Otherwise the server answers `DASHBOARD_SETTING_CLEAR_REQUIRED`.

## es

- **Profundidad para los paneles.** En el editor, elige **Profundidad** en **Aspecto del tablero** para añadir sombras en capas o un acabado de vidrio. Un panel solo se eleva si muestra una alarma o una lectura que alcanza un umbral de nivel `major` o `critical`. Crea un enlace público nuevo para mostrar este aspecto en un panel que ya habías compartido.
- **Quitar la profundidad o un pase de escenas mediante la API.** `canvas.depth` y `broadcast` se conservan al reemplazar un borrador. Para eliminar uno, envía `clearSettings` con `CANVAS_DEPTH`, `BROADCAST` o ambos, junto con el `expectedUpdatedAt` actual del borrador. De lo contrario, el servidor responde `DASHBOARD_SETTING_CLEAR_REQUIRED`.

## zh-CN

- **仪表板立体外观。** 在仪表板编辑器的“看板外观”中选择“立体”，即可添加多层阴影或玻璃效果。只有当面板显示告警，或读数达到 `major` 或 `critical` 级别的阈值时，面板才会升起。对于已分享的仪表板，请创建新的公开链接以显示该外观。
- **通过 API 清除立体外观或场景轮播。** 替换草稿时必须保留 `canvas.depth` 和 `broadcast`。如需清除，请发送 `clearSettings`，指定 `CANVAS_DEPTH`、`BROADCAST` 或两者，并提供草稿当前的 `expectedUpdatedAt`。否则服务器会返回 `DASHBOARD_SETTING_CLEAR_REQUIRED`。
