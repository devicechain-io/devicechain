---
section: whats-new
---

## en

- **Averages over a time window in calculated metrics (Preview).** A formula can average one measured number over the last 1 minute to 24 hours, as in `window.avg(temp, "15m")`. **Average over time…** in the formula editor writes it for you, and you can try it there on a device's stored readings. In the API, `windowEstimate` explains those values, and `historyOnly` marks a metric that can be tried but not published.

  **Publishing is off by default.** Until the operator turns on `liveAveragesPreview.enabled`, such a profile can only be saved as a draft, and `dcctl product apply` refuses to publish it before writing anything; `--no-publish` saves the draft. With the setting on, every arriving reading gives a new average. Alarms use it at once; charts, history and latest values can be about 10 seconds behind. A late reading counts in later averages and never changes a stored one. One window holds at most 1,024 readings, and the formula editor shows the limits and what your tenant uses.

  Turn the setting on in an upgrade of its own, after every pod runs v2.2: `dcctl upgrade` checks that, and that the message broker has room for the stream it adds (up to 1 GiB).

## es

- **Promedios en una ventana de tiempo en las métricas calculadas (vista previa).** Una fórmula puede promediar un número medido durante el último minuto o hasta las últimas 24 horas, como en `window.avg(temp, "15m")`. **Promedio en el tiempo…** la escribe por ti en el editor de fórmulas, y allí puedes probarla con las lecturas almacenadas de un dispositivo. En la API, `windowEstimate` explica esos valores y `historyOnly` marca una métrica que se puede probar pero no publicar.

  **La publicación está desactivada por defecto.** Hasta que el operador active `liveAveragesPreview.enabled`, un perfil así solo se puede guardar como borrador, y `dcctl product apply` rechaza publicarlo antes de escribir nada; `--no-publish` guarda el borrador. Con el ajuste activado, cada lectura que llega da un promedio nuevo. Las alarmas lo usan de inmediato; los gráficos, el historial y los últimos valores pueden ir unos 10 segundos por detrás. Una lectura tardía cuenta en los promedios siguientes y nunca cambia uno almacenado. Una ventana contiene como máximo 1024 lecturas, y el editor de fórmulas muestra los límites y lo que usa tu inquilino.

  Activa el ajuste en una actualización propia, cuando todos los pods ejecuten v2.2: `dcctl upgrade` lo comprueba, y también que en el broker de mensajería quepa el flujo que añade (hasta 1 GiB).

## zh-CN

- **计算指标中的时间窗口平均值（预览）。** 公式可以计算某个测量数值在最近 1 分钟到 24 小时内的平均值，例如 `window.avg(temp, "15m")`。公式编辑器中的**时间平均值…** 会为你写好公式，你也可以在那里用设备已存储的读数试用。在 API 中，`windowEstimate` 说明这些数值，`historyOnly` 标记可以试用但不能发布的指标。

  **发布默认关闭。** 在运维人员启用 `liveAveragesPreview.enabled` 之前，这样的配置文件只能保存为草稿，`dcctl product apply` 会在写入任何内容之前拒绝发布；`--no-publish` 会保存草稿。启用该设置后，每次到达的上报都会产生新的平均值。告警会立即使用它；图表、历史记录和最新值可能滞后约 10 秒。迟到的上报会计入之后的平均值，绝不会改变已存储的平均值。一个窗口最多容纳 1,024 次上报，公式编辑器会显示上限和你的租户的用量。

  请在所有 Pod 都运行 v2.2 之后，通过一次单独的升级启用该设置：`dcctl upgrade` 会检查这一点，并检查消息代理是否容纳得下它新增的流（最多 1 GiB）。
