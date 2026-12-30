---
section: whats-new
---

## en

- Preview: a device behind an edge gateway can receive its configuration, and report on it, through that gateway. It is off by default. Keep it off until every platform pod and every participating edge agent runs this release. Then turn on `gatewayConfigPreview.enabled` in an upgrade of its own, and after that set `childConfiguration` on the edge agents. If you turn `childConfiguration` off again on an agent, reports from its devices still wait there: at most nine per device and 576 in all, the oldest leave first, and the rest are sent when it is on again.

## es

- Vista previa: un dispositivo situado detrás de una pasarela de borde puede recibir su configuración, e informar sobre ella, a través de esa pasarela. Está desactivado de forma predeterminada. Mantenla desactivada hasta que todos los pods de la plataforma y todos los agentes de borde que participen ejecuten esta versión. Después activa `gatewayConfigPreview.enabled` en una actualización independiente y, a continuación, define `childConfiguration` en los agentes de borde. Si vuelves a desactivar `childConfiguration` en un agente, los informes de sus dispositivos siguen esperando allí: nueve por dispositivo y 576 en total como máximo; se descartan primero los más antiguos y el resto se envía cuando se vuelve a activar.

## zh-CN

- 预览功能：位于边缘网关后面的设备可以通过该网关接收配置并上报配置结果。该功能默认关闭。在所有平台 Pod 和所有参与的边缘代理都运行此版本之前，请保持关闭。然后通过一次独立升级启用 `gatewayConfigPreview.enabled`，最后在边缘代理上设置 `childConfiguration`。如果在代理上关闭 `childConfiguration`，其设备的上报仍会在代理上等待：每台设备最多 9 条，总共最多 576 条，超出时先丢弃最旧的；重新开启后会发送其余上报。
