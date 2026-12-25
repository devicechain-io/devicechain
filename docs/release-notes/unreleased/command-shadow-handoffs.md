---
section: before-upgrade
order: 60
---

## en

- **Remove variables the chart now sets.** The chart sets `DC_POD_NAME`, `DC_NODE_NAME` and `DC_COMMAND_RELEASE` for command delivery. Entries with these names in `functionalAreas.command-delivery.extraEnv` are ignored and can be removed.

## es

- **Elimina las variables que ahora define el chart.** El chart define `DC_POD_NAME`, `DC_NODE_NAME` y `DC_COMMAND_RELEASE` para el servicio de entrega de comandos. Las entradas con esos nombres en `functionalAreas.command-delivery.extraEnv` se ignoran y se pueden eliminar.

## zh-CN

- **移除现在由 Chart 设置的变量。** Chart 会为命令投递服务设置 `DC_POD_NAME`、`DC_NODE_NAME` 和 `DC_COMMAND_RELEASE`。`functionalAreas.command-delivery.extraEnv` 中使用这些名称的条目会被忽略，可以删除。
