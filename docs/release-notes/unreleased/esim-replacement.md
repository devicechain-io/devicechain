---
section: before-upgrade
---

## en

- **eSIM reports after a hardware replacement.** Wait for every replica to upgrade, then reconnect devices and resend their reports. After a replacement, give the incoming unit the `replacement.id` from `replaceDevice` and publish eSIM reports to its topic with `~{replacementId}` appended: they are recorded at once. Reports on the usual topic are recorded again 13 hours after the replacement, at QoS 0 or 1 only; a QoS 2 report there is refused, and firmware that reports only on change must report again after that time. Refused reports are counted under `replaced_unit` and dead-lettered under the device.

## es

- **Informes de eSIM tras sustituir el hardware.** Espere a que se actualicen todas las réplicas, vuelva a conectar los dispositivos y reenvíe sus informes. Tras una sustitución, entregue a la unidad nueva el `replacement.id` de `replaceDevice` y publique los informes de eSIM en su tema con `~{replacementId}` añadido: se registran de inmediato. Los informes en el tema habitual se vuelven a registrar 13 horas después de la sustitución, solo con QoS 0 o 1; un informe con QoS 2 en ese tema se rechaza, y un firmware que solo informa cuando hay cambios debe volver a informar pasado ese tiempo. Los informes rechazados se cuentan con el motivo `replaced_unit` y se envían a la cola de mensajes fallidos con el dispositivo.

## zh-CN

- **更换硬件后的 eSIM 报告。** 等所有副本升级后，重新连接设备并重新上报。更换后，请将 `replaceDevice` 返回的 `replacement.id` 配置到新设备上，并在其报告主题末尾加上 `~{replacementId}` 来发布 eSIM 报告：这些报告会立即被记录。常规主题上的报告在更换 13 小时后会重新被记录，但仅限 QoS 0 或 1；该主题上的 QoS 2 报告会被拒绝，仅在变化时才报告的固件须在此之后再报告一次。被拒绝的报告计入 `replaced_unit`，并以该设备的名义写入死信。
