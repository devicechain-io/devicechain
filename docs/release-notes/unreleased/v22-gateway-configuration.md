---
section: whats-new
---

## en

- Preview: a device behind an edge gateway can receive its configuration, and report on it, through that gateway. It is off by default. Keep it off until every platform pod and every participating edge agent runs this release. Then turn on `gatewayConfigPreview.enabled` in an upgrade of its own, and after that set `childConfiguration` on the edge agents. If you upgraded with `--skip-infrastructure`, run an upgrade without it first, so that the broker has the permissions this needs. If you turn `childConfiguration` off again on an agent, reports from its devices still wait there: at most nine per device and 576 in all, and the oldest leave first. When it is on again, the agent reads the rest, but it drops a status that no longer matches a delivery it holds, for example one published after that delivery expired. After a long interruption, have each device send `sync` again and report the status of the current revision.

## es

- Vista previa: un dispositivo situado detrás de una pasarela de borde puede recibir su configuración, e informar sobre ella, a través de esa pasarela. Está desactivado de forma predeterminada. Mantenla desactivada hasta que todos los pods de la plataforma y todos los agentes de borde que participen ejecuten esta versión. Después activa `gatewayConfigPreview.enabled` en una actualización independiente y, a continuación, define `childConfiguration` en los agentes de borde. Si actualizaste con `--skip-infrastructure`, ejecuta antes una actualización sin esa opción para que el broker tenga los permisos necesarios. Si vuelves a desactivar `childConfiguration` en un agente, los informes de sus dispositivos siguen esperando allí: nueve por dispositivo y 576 en total como máximo; y se descartan primero los más antiguos. Cuando se vuelve a activar, el agente lee el resto, pero descarta un estado que ya no corresponde a una entrega que conserve, por ejemplo uno publicado después de que esa entrega caducara. Tras una interrupción larga, haz que cada dispositivo envíe `sync` de nuevo e informe del estado de la revisión actual.

## zh-CN

- 预览功能：位于边缘网关后面的设备可以通过该网关接收配置并上报配置结果。该功能默认关闭。在所有平台 Pod 和所有参与的边缘代理都运行此版本之前，请保持关闭。然后通过一次独立升级启用 `gatewayConfigPreview.enabled`，最后在边缘代理上设置 `childConfiguration`。如果升级时使用了 `--skip-infrastructure`，请先执行一次不带该选项的升级，使消息代理具有所需的权限。如果在代理上关闭 `childConfiguration`，其设备的上报仍会在代理上等待：每台设备最多 9 条，总共最多 576 条，超出时先丢弃最旧的。重新开启后，代理会读取其余上报，但与其仍持有的下发记录不再匹配的状态会被丢弃，例如在该次下发过期之后发布的状态。长时间中断后，请让每台设备重新发送 `sync`，并上报当前修订版本的状态。
