---
section: before-upgrade
---

## en

- **eSIM reports after a hardware replacement.** Wait for every replica to upgrade, then reconnect devices and resend their reports. After a replacement, the incoming unit's reports on its usual topic are recorded again after about 13 hours, once no session of the outgoing unit can still be open. For an immediate result, give the unit the `replacement.id` from `replaceDevice` and publish eSIM reports to its topic with `~{replacementId}` appended. Refused reports are counted under `replaced_unit` and dead-lettered under the device.

## es

- **Informes de eSIM tras sustituir el hardware.** Espere a que se actualicen todas las réplicas, vuelva a conectar los dispositivos y reenvíe sus informes. Tras una sustitución, los informes de la unidad nueva en su tema habitual se vuelven a registrar unas 13 horas después, cuando ya no puede quedar abierta ninguna sesión de la unidad retirada. Para un resultado inmediato, entregue a la unidad el `replacement.id` de `replaceDevice` y publique los informes de eSIM en su tema con `~{replacementId}` añadido. Los informes rechazados se cuentan con el motivo `replaced_unit` y se envían a la cola de mensajes fallidos con el dispositivo.

## zh-CN

- **更换硬件后的 eSIM 报告。** 等所有副本升级后，重新连接设备并重新上报。更换后约 13 小时，旧设备的会话已不可能仍然打开，此后新设备在常规主题上的报告会重新被记录。如需立即生效，请将 `replaceDevice` 返回的 `replacement.id` 配置到新设备上，并在其报告主题末尾加上 `~{replacementId}` 来发布 eSIM 报告。被拒绝的报告计入 `replaced_unit`，并以该设备的名义写入死信。
