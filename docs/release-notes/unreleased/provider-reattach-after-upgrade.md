---
section: whats-new
---

## en

- **Provider console after an upgrade.** Once a dcctl-managed upgrade has finished and the console is public again, you can use `dcctl fleet-manager provider uninstall` and then `dcctl fleet-manager provider install` at the installed release. Use the original plan, escrow and trust files, a fresh request ID for each operation and no temporary password. The observer and databases stay in place. Sign in again after reattachment. This workflow is unavailable if the provider has a rotation history, including an aborted rotation.

## es

- **Consola del proveedor después de una actualización.** Una vez que termine la actualización gestionada por dcctl y la consola vuelva a estar publicada, puedes ejecutar `dcctl fleet-manager provider uninstall` y después `dcctl fleet-manager provider install` con la versión instalada. Usa el plan, el archivo de custodia y los archivos de confianza originales, un identificador de solicitud nuevo para cada operación y ninguna contraseña temporal. Se conservan el observador y las bases de datos. Vuelve a iniciar sesión tras la reconexión. Esta opción no está disponible si el proveedor tiene un historial de rotaciones, incluso si se cancelaron.

## zh-CN

- **升级后重新连接提供方控制台。** 由 dcctl 管理的升级完成且控制台重新发布后，可以使用已安装版本的 `dcctl fleet-manager provider uninstall`，然后运行 `dcctl fleet-manager provider install`。请使用原有的计划、托管文件和信任文件，为每次操作指定新的请求 ID，并省略临时密码。观察器和数据库会保留。重新连接后请再次登录。如果提供方有轮换记录（包括已中止的轮换），则无法使用此流程。
