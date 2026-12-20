---
section: whats-new
---

## en

- **Rerun claims readiness after every pod is on v2.0.** After the v2.0 database migrations, a check from a v1.18 pod can report `DATABASE_GUARD_MISSING` for device management and command delivery during the rollout.
- **Check which pods may write to the database.** This check is off by default. For installations that already run it, `tenantControlAdmissionReadiness` uses the release's image list to narrow down which pods could write device configuration or command records. It leaves out a pod from another service only when the pod is ready and every container matches a verified release image and runs its original entrypoint. Pods with unknown images or unverified containers still count as possible writers. The check still probes device management and command delivery pods and reports `LIVE_OLD_WRITER` during a rollout if they use the older write protocol. Control enforcement is switched off.

## es

- **Repite la comprobación de preparación de claims cuando todos los pods ejecuten v2.0.** Tras las migraciones de base de datos de v2.0, una comprobación desde un pod de v1.18 puede indicar `DATABASE_GUARD_MISSING` para la gestión de dispositivos y la entrega de comandos durante el despliegue.
- **Comprobación de qué pods podrían escribir en la base de datos.** Esta comprobación está desactivada de forma predeterminada. En las instalaciones que ya la usan, `tenantControlAdmissionReadiness` consulta la lista de imágenes de la versión para identificar qué pods podrían escribir configuraciones de dispositivos o registros de comandos. Solo descarta un pod de otro servicio si está listo y todos sus contenedores coinciden con imágenes verificadas de la versión y conservan el punto de entrada original. Los pods con imágenes desconocidas o contenedores sin verificar siguen contando como posibles orígenes de escritura. La comprobación sigue consultando a los pods de gestión de dispositivos y de entrega de comandos. Durante un despliegue, indica `LIVE_OLD_WRITER` si usan el protocolo de escritura anterior. Las reglas de control siguen sin aplicarse.

## zh-CN

- **所有 Pod 都运行 v2.0 后，请重新检查控制声明的就绪状态。** v2.0 的数据库迁移完成后，在滚动升级期间通过 v1.18 Pod 运行检查，可能会看到设备管理和命令下发服务报告 `DATABASE_GUARD_MISSING`。
- **检查哪些 Pod 可能写入数据库。** 此项检查默认关闭。对于已经运行这项检查的实例，`tenantControlAdmissionReadiness` 会根据当前版本的镜像清单，缩小可能写入设备配置或命令记录的 Pod 范围。只有其他服务的 Pod 已就绪，且其中所有容器都使用经过验证的发布镜像并保留原有入口点，才会将该 Pod 排除。镜像不明或容器无法验证的 Pod 仍视为可能写入。检查仍会探测设备管理和命令下发的 Pod。如果这些 Pod 在滚动升级期间仍使用旧版写入协议，检查结果会显示 `LIVE_OLD_WRITER`。本版本不强制执行控制规则。
