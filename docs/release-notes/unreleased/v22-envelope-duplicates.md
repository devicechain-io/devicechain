---
section: whats-new
---

## en

- With event envelopes on, `jetstream_publish_duplicates_total` now counts a duplicate envelope under the `writer` that started it, `capture` or `resolution`. Before, some duplicates from `capture` were counted under `resolution`. Check any panel or alert that selects one of these labels. While old and new pods run side by side, both ways of counting appear.

## es

- Con los sobres de eventos activados, `jetstream_publish_duplicates_total` cuenta ahora un sobre duplicado bajo el `writer` que lo inició, `capture` o `resolution`. Antes, algunos duplicados de `capture` se contaban bajo `resolution`. Revisa los paneles o alertas que seleccionen una de estas etiquetas. Mientras conviven pods antiguos y nuevos aparecen las dos formas de contar.

## zh-CN

- 启用事件信封后，`jetstream_publish_duplicates_total` 现在将重复的信封计入发起它的 `writer`，即 `capture` 或 `resolution`。此前，`capture` 的部分重复被计入 `resolution`。请检查按这些标签筛选的面板或告警。新旧 Pod 并行运行期间，两种计数方式会同时出现。
