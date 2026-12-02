---
section: before-upgrade
---

## en

- **`mcp`, `sparkplug-ingest` and `lwm2m-ingest` refuse a rollout that surges.** These areas can only run one serving pod, and each ships with `strategy: Recreate`. Overriding one to `strategy: RollingUpdate` while the chart-wide `rollingUpdate.maxSurge` is above 0 (the default is 1) used to render, and every rollout then started the new pod before stopping the old one, so two pods served at once: for `mcp`, clients failed partway through with "session not found". The chart now refuses that combination with the area's own reason. If you set `functionalAreas.<area>.strategy: RollingUpdate` for any of these three, remove the override (back to `Recreate`) before upgrading, or set `rollingUpdate.maxSurge: 0` and `rollingUpdate.maxUnavailable: 1`; note that those two settings apply to every area. Installs that keep the shipped strategy are unaffected.

## es

- **`mcp`, `sparkplug-ingest` y `lwm2m-ingest` rechazan un despliegue que crea pods adicionales.** Estas áreas solo pueden ejecutar un pod que atienda tráfico, y cada una se distribuye con `strategy: Recreate`. Cambiar una a `strategy: RollingUpdate` mientras el valor global `rollingUpdate.maxSurge` era mayor que 0 (el predeterminado es 1) se renderizaba, y cada despliegue iniciaba el pod nuevo antes de detener el antiguo, así que dos pods atendían a la vez: en `mcp`, los clientes fallaban a mitad de camino con "session not found". El chart ahora rechaza esa combinación con el motivo propio del área. Si estableció `functionalAreas.<area>.strategy: RollingUpdate` en alguna de estas tres, quite la sustitución (vuelve a `Recreate`) antes de actualizar, o establezca `rollingUpdate.maxSurge: 0` y `rollingUpdate.maxUnavailable: 1`; tenga en cuenta que esos dos valores se aplican a todas las áreas. Las instalaciones que conservan la estrategia distribuida no se ven afectadas.

## zh-CN

- **`mcp`、`sparkplug-ingest` 和 `lwm2m-ingest` 拒绝会额外创建 Pod 的滚动发布。** 这些区域只能运行一个提供服务的 Pod，且均默认使用 `strategy: Recreate`。以前，将其中之一改为 `strategy: RollingUpdate`，同时全局的 `rollingUpdate.maxSurge` 大于 0（默认为 1）时，chart 仍会渲染，于是每次发布都会先启动新 Pod 再停止旧 Pod，两个 Pod 同时提供服务：对 `mcp` 而言，客户端会在中途因 "session not found" 而失败。chart 现在会拒绝这种组合，并给出该区域自身的原因。如果您为这三个区域中的任何一个设置了 `functionalAreas.<area>.strategy: RollingUpdate`，请在升级前移除该覆盖（恢复为 `Recreate`），或设置 `rollingUpdate.maxSurge: 0` 和 `rollingUpdate.maxUnavailable: 1`；请注意这两个设置适用于所有区域。保留默认策略的安装不受影响。
