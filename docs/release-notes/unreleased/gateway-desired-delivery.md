---
section: before-upgrade
---

## en

- Leave `gatewayConfigPreview.enabled` off (the default) during upgrades. Device management now records the gateway destination and a fingerprint of the exact configuration message so it can verify a lost acknowledgement. Turn it on in an upgrade of its own afterwards, then set `childConfiguration` on the edge agents.

## es

- Mantén desactivada `gatewayConfigPreview.enabled` (el valor predeterminado) durante las actualizaciones. La gestión de dispositivos ahora guarda el destino de la pasarela y la huella del mensaje de configuración exacto para verificar la entrega si se pierde la confirmación. Actívala después en una actualización independiente y, a continuación, define `childConfiguration` en los agentes de borde.

## zh-CN

- 升级期间请保持 `gatewayConfigPreview.enabled` 关闭（默认值）。设备管理服务现在会记录目标网关地址和配置消息原文的指纹，以便在确认丢失时核实代理是否已接收消息。之后请通过一次独立升级启用，再在边缘代理上设置 `childConfiguration`。
