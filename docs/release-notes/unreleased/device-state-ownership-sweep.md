---
section: whats-new
---

## en

- **Device state.** When the service secret and the device-management and user-management endpoints are configured, updated pods reconcile device ownership at startup and every ten minutes. These checks can repair a missed transfer even if the device stays silent. A concurrent ownership change can defer a repair to a later pass. Finish the device-state rollout before relying on this recovery path.

## es

- **Estado del dispositivo.** Cuando están configurados el secreto de servicio y los puntos de conexión de device-management y user-management, los pods actualizados concilian la propiedad de los dispositivos al iniciarse y cada diez minutos. Estas comprobaciones pueden reparar una transferencia omitida aunque el dispositivo no vuelva a enviar datos. Un cambio de propietario simultáneo puede aplazar la reparación a una pasada posterior. Termine el despliegue de device-state antes de confiar en esta vía de recuperación.

## zh-CN

- **设备状态。** 配置了服务密钥以及 device-management 和 user-management 端点后，升级后的 Pod 会在启动时及此后每十分钟核对设备所有权。即使设备不再上报数据，这些检查也可以修复被遗漏的所有权转移。并发的所有权变更可能使修复推迟到后续一轮。请先完成 device-state 的滚动升级，再依赖这一恢复途径。
