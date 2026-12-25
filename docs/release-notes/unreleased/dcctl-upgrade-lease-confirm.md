---
section: whats-new
order: 252
---

## en

- **`dcctl upgrade` checks the cluster lease before recording upgrade settings.** If another process takes over the lease while the command reads the Instance declaration, the original run now stops before recording its target version and settings.

## es

- **`dcctl upgrade` comprueba el bloqueo del clúster antes de registrar la configuración de la actualización.** Si otro proceso asume el bloqueo mientras el comando lee la declaración de la instancia, la ejecución original se detiene antes de registrar la versión de destino y su configuración.

## zh-CN

- **`dcctl upgrade` 会在记录升级设置之前确认仍持有集群租约。** 如果命令读取实例声明时租约被其他进程接管，原来的升级进程会在记录目标版本和设置之前停止。
