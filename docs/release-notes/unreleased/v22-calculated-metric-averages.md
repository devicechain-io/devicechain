---
section: whats-new
---

## en

- **Averages over a time window in calculated metrics (Preview).** A formula can average one measured number over the last 1 minute to 24 hours, as in `window.avg(temp, "15m")`. You can save it as a draft and try it on a device's stored readings in the formula editor. It works on stored readings only: a profile with such a formula cannot be published yet, so rules, alarms and live charts cannot use it. `dcctl product apply` refuses to publish it before writing anything; `--no-publish` saves the draft. In the API, `historyOnly` marks such a metric and `windowEstimate` explains its values.

## es

- **Promedios en una ventana de tiempo en las métricas calculadas (vista previa).** Una fórmula puede promediar un número medido durante el último minuto o hasta las últimas 24 horas, como en `window.avg(temp, "15m")`. Puedes guardarla como borrador y probarla con las lecturas almacenadas de un dispositivo en el editor de fórmulas. Solo funciona con lecturas almacenadas: un perfil con una fórmula así todavía no se puede publicar, por lo que las reglas, las alarmas y los gráficos en vivo no pueden usarla. `dcctl product apply` rechaza publicarla antes de escribir nada; `--no-publish` guarda el borrador. En la API, `historyOnly` marca una métrica así y `windowEstimate` explica sus valores.

## zh-CN

- **计算指标中的时间窗口平均值（预览）。** 公式可以计算某个测量数值在最近 1 分钟到 24 小时内的平均值，例如 `window.avg(temp, "15m")`。你可以将其保存为草稿，并在公式编辑器中用设备已存储的读数试用。它仅适用于已存储的读数：包含此类公式的配置文件目前还不能发布，因此规则、告警和实时图表无法使用它。`dcctl product apply` 会在写入任何内容之前拒绝发布；`--no-publish` 会保存草稿。在 API 中，`historyOnly` 标记此类指标，`windowEstimate` 说明其数值。
