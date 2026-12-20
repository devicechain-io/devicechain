---
section: before-upgrade
---

## en

- **eSIM reports after hardware replacement.** Wait for all replicas to upgrade, then reconnect and resend. Provision the incoming device with the latest `replacement.id` from `replaceDevice`. Append `~{replacementId}` to its MQTT report topic for eSIM inventory only. Earlier sessions cannot refill the inventory. Operators can use `seedDeviceEsim` for devices that cannot change topics.

## es

- **Informes de eSIM tras sustituir el hardware.** Espere a que se actualicen todas las réplicas, vuelva a conectar el dispositivo y reenvíe el informe. Configure la unidad nueva con el último `replacement.id` de `replaceDevice`. Añada `~{replacementId}` al tema MQTT de informes solo para el inventario de eSIM. Las sesiones anteriores no pueden volver a rellenar el inventario. Los operadores pueden usar `seedDeviceEsim` si el dispositivo no admite el cambio de tema.

## zh-CN

- **更换硬件后的 eSIM 报告。** 等所有副本升级后再重新连接并重新上报。请为新设备配置 `replaceDevice` 返回的最新 `replacement.id`。仅在上报 eSIM 清单时，在 MQTT 报告主题末尾加上 `~{replacementId}`。旧会话无法重新填入清单。若设备无法更改主题，操作员可使用 `seedDeviceEsim`。
