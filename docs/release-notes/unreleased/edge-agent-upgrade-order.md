---
section: before-upgrade
order: 6
---

## en

- **Upgrade the platform before the edge agents.** A v2.1 edge agent reports its status to the platform. An older platform does not know the report and records each one as a failed message. If an agent has to go first, set `status.disabled` in its configuration until the platform is upgraded.

## es

- **Actualiza la plataforma antes que los agentes de borde.** Un agente de borde v2.1 informa de su estado a la plataforma. Una plataforma anterior no conoce el informe y registra cada uno como mensaje fallido. Si un agente tiene que ir primero, define `status.disabled` en su configuración hasta actualizar la plataforma.

## zh-CN

- **先升级平台，再升级边缘代理。** v2.1 边缘代理会向平台报告自身状态。较早的平台不认识该报告，会把每一条记录为失败消息。如果必须先升级某个代理，请在其配置中设置 `status.disabled`，直到平台升级完成。
