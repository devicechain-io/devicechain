---
section: before-upgrade
---

## en

- **Control claims during rolling upgrades.** Device management and command delivery install database checks for the minimum writer protocol. The minimum stays at zero, so v1.18 and v2.0 replicas can continue writing in SHADOW together. Enforcement remains disabled. No configuration change is needed.

## es

- **Reclamaciones de control durante las actualizaciones graduales.** Los servicios de gestión de dispositivos y entrega de comandos instalan comprobaciones en la base de datos para la versión mínima del protocolo de escritura. El mínimo sigue siendo cero, por lo que las réplicas de v1.18 y v2.0 pueden seguir escribiendo en modo SHADOW al mismo tiempo. La aplicación de la política sigue deshabilitada. No hace falta cambiar la configuración.

## zh-CN

- **滚动升级期间的控制权声明。** 设备管理和命令传递服务会在数据库中安装检查写入协议最低版本的机制。最低版本保持为零，因此 v1.18 和 v2.0 副本仍可同时在 SHADOW 模式下写入。强制执行仍处于禁用状态，无需更改配置。
