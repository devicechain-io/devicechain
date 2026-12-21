---
section: whats-new
---

## en

- **Provider console (Preview).** Use `dcctl fleet-manager provider uninstall` to keep the observer and provider state, then `provider install` for fresh sign-ins. Mark both database backups with the same new recovery point before using offline `provider restore`. Keep one request ID through restore and installation. The marker is not proof of origin, so choose the two backups from your backup system's own records. Upgrade and credential rotation are refused after a reattachment or restore, and uninstall after an upgrade or rotation, until a later release.

## es

- **Consola del proveedor (vista previa).** Usa `dcctl fleet-manager provider uninstall` para conservar el observador y el estado del proveedor y luego `provider install` para iniciar sesiones nuevas. Marca ambas copias de las bases con el mismo punto de recuperación nuevo antes de usar `provider restore` sin conexión. Mantén un solo ID de solicitud durante la restauración y la instalación. La marca no prueba el origen, así que elige las dos copias según los registros de tu sistema de copias. Hasta una versión posterior, se rechazan la actualización y la rotación de credenciales tras una reconexión o una restauración, y la desinstalación tras una actualización o una rotación.

## zh-CN

- **提供商控制台（预览）。** 使用 `dcctl fleet-manager provider uninstall` 保留观察者和提供商状态，再用 `provider install` 重新登录。离线执行 `provider restore` 前，使用同一个新的恢复点标记两个数据库的备份。恢复和安装沿用同一请求 ID。标记不能证明备份来源，请依据备份系统自身的记录选择这两份备份。在后续版本之前，重新连接或恢复之后不能升级或轮换凭据，升级或轮换之后也不能卸载。
