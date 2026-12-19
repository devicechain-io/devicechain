---
section: before-upgrade
---

## en

- Device management now records tenant activation and release proofs separately. The upgrade leaves tenants in SHADOW. During a staged transition, device configuration writes must wait, including writes from older pods. Finish the rollout before activation.

## es

- La gestión de dispositivos ahora registra por separado las pruebas de activación y liberación de cada inquilino. La actualización mantiene a los inquilinos en SHADOW. Durante una transición, las escrituras de configuración de dispositivos deben esperar, incluidas las de pods anteriores. Complete el despliegue antes de la activación.

## zh-CN

- 设备管理现在会单独记录每个租户的激活和解除限制凭据。升级后，租户仍处于 SHADOW 模式。切换期间，设备配置写入必须等待，旧版 Pod 发起的写入也不例外。请在滚动升级完成后再激活。
