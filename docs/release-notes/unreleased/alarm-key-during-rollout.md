---
section: before-upgrade
---

## en

- **Use the alarm key if the name is missing during the rollout.** When a v1.18 pod updates an alarm from a rule, the name and reading details can become unavailable. The Console home page and dashboard alarm widgets show the key when the name is missing. A new raise on v2.0 with rule details restores the name. The metric and unit can return when a new raise includes a reading. Alarms continue to raise and clear as usual.

## es

- **Usa la clave de alarma si falta el nombre durante el despliegue.** Cuando un pod de v1.18 actualiza una alarma a partir de una regla, es posible que el nombre y los detalles de la lectura dejen de estar disponibles. El inicio de la consola y los widgets de alarmas de los paneles muestran la clave si falta el nombre. Una nueva activación en v2.0 con los detalles de la regla recupera el nombre. La métrica y la unidad pueden volver cuando una nueva activación incluya una lectura. Las alarmas se siguen activando y despejando como de costumbre.

## zh-CN

- **滚动部署期间如果缺少告警名称，请使用告警键。** v1.18 Pod 根据规则更新告警后，名称和读数详情可能暂时不可用。缺少名称时，控制台首页和仪表板告警组件会显示告警键。v2.0 再次触发告警并附带规则详情时，会恢复告警名称。如果再次触发时包含读数，指标和单位也可以恢复。告警仍会照常触发和清除。
