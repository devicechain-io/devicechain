---
section: whats-new
---

## en

- **Device state.** If a pod stops during a database outage on the last delivery of an ownership change, its replacement can recover the change from the broker. The former owner no longer has to wait for the device to report again to lose access. Device state also rejects out-of-range device incarnation IDs before they can erase stored readings.

## es

- **Estado del dispositivo.** Si un pod se detiene durante una interrupción de la base de datos en la última entrega de un cambio de propietario, el pod que lo sustituye puede recuperar el cambio del intermediario de mensajes. El propietario anterior pierde el acceso sin esperar a que el dispositivo vuelva a enviar datos. El servicio también rechaza los identificadores de encarnación fuera de rango antes de que puedan borrar las lecturas almacenadas.

## zh-CN

- **设备状态。** 如果数据库中断期间，Pod 在最后一次接收设备所有权变更消息时停止，接替它的 Pod 可以从消息代理恢复该变更。无需等待设备再次上报，原所有者就会失去访问权限。设备状态服务还会拒绝超出范围的设备实例标识符，防止已保存的读数被清除。
