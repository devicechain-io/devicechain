---
section: before-upgrade
---

## en

- Leave `DC_GATEWAY_DESIRED_PREVIEW` off (the default) during upgrades. Device management now records the gateway destination and a fingerprint of the exact configuration message so it can verify a lost acknowledgement. Child configuration through a gateway is still unavailable.

## es

- Mantén desactivada `DC_GATEWAY_DESIRED_PREVIEW` (el valor predeterminado) durante las actualizaciones. La gestión de dispositivos ahora guarda el destino de la pasarela y la huella del mensaje de configuración exacto para verificar la entrega si se pierde la confirmación. La configuración de dispositivos secundarios mediante una pasarela aún no está disponible.

## zh-CN

- 升级期间请保持 `DC_GATEWAY_DESIRED_PREVIEW` 关闭（默认值）。设备管理服务现在会记录目标网关地址和配置消息原文的指纹，以便在确认丢失时核实代理是否已接收消息。通过网关配置子设备的功能尚未开放。
