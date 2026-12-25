---
section: before-upgrade
---

## en

- **Finish the dashboard-management rollout before using Depth or Broadcast show.** If existing drafts already use these settings, pause definition saves until the old pods drain. Reload open console editors before resuming. Starting in v2.0, replacing a draft definition must preserve `canvas.depth` and `broadcast` when they are set. To remove either setting, send `clearSettings` with `CANVAS_DEPTH`, `BROADCAST`, or both, plus the draft's current `expectedUpdatedAt`. The server returns `DASHBOARD_SETTING_CLEAR_REQUIRED` when a replacement would clear a setting without explicit intent.

## es

- **Completa el despliegue de dashboard-management antes de usar Profundidad o Pase de escenas.** Si ya hay borradores con estos ajustes, suspende el guardado de definiciones hasta que se retiren los pods antiguos. Recarga los editores abiertos de la consola antes de reanudar el trabajo. A partir de v2.0, al reemplazar una definición de borrador se deben conservar `canvas.depth` y `broadcast` si están configurados. Para eliminar cualquiera de ellos, envía `clearSettings` con `CANVAS_DEPTH`, `BROADCAST` o ambos, junto con el `expectedUpdatedAt` actual del borrador. El servidor devuelve `DASHBOARD_SETTING_CLEAR_REQUIRED` si el reemplazo eliminaría un ajuste sin indicarlo expresamente.

## zh-CN

- **使用立体或场景轮播设置前，请先完成 dashboard-management 的滚动部署。** 如果已有草稿使用这些设置，请暂停保存定义，直到旧 Pod 全部退出。恢复操作前，请重新加载已打开的控制台编辑器。从 v2.0 起，替换草稿定义时必须保留已设置的 `canvas.depth` 和 `broadcast`。如需清除任一设置，请在 `clearSettings` 中指定 `CANVAS_DEPTH`、`BROADCAST` 或两者，并同时提供草稿当前的 `expectedUpdatedAt`。如果替换操作会清除未明确指定的设置，服务器将返回 `DASHBOARD_SETTING_CLEAR_REQUIRED`。
