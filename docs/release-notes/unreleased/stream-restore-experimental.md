---
section: whats-new
---

## en

- **Messaging stream restore: experimental, not supported in this release.** `dcctl` contains the first parts of a restore for the instance's messaging streams, held behind `DCCTL_EXPERIMENTAL_STREAM_RESTORE=1`. Without that variable nothing changes: restore does not touch streams, and the hidden `dcctl backup --checkpoint` option is refused. The experimental path is not documented as a recovery procedure, has not passed its disaster-recovery rehearsal, and still refuses to resume an instance after restoring streams because a safeguard it needs is not built yet. Do not use it on an instance you depend on. Keep restoring the database and the root-key escrow as described in the backup documentation.

## es

- **Restauración de streams de mensajería: experimental, no compatible en esta versión.** `dcctl` incluye las primeras piezas de una restauración de los streams de mensajería de la instancia, protegidas tras `DCCTL_EXPERIMENTAL_STREAM_RESTORE=1`. Sin esa variable no cambia nada: la restauración no toca los streams y la opción oculta `dcctl backup --checkpoint` se rechaza. La ruta experimental no está documentada como procedimiento de recuperación, no ha superado su ensayo de recuperación ante desastres y aún se niega a reanudar una instancia tras restaurar streams porque falta una salvaguarda que necesita. No la use en una instancia de la que dependa. Siga restaurando la base de datos y el depósito de la clave raíz como indica la documentación de copias de seguridad.

## zh-CN

- **消息流恢复：实验性，本版本不受支持。** `dcctl` 包含实例消息流恢复功能的最初部分，由 `DCCTL_EXPERIMENTAL_STREAM_RESTORE=1` 控制。未设置该变量时没有任何变化：恢复不会触及消息流，隐藏的 `dcctl backup --checkpoint` 选项也会被拒绝。该实验路径未被记录为恢复流程，尚未通过灾难恢复演练，并且在恢复消息流后仍会拒绝恢复实例运行，因为它所需的一项保护措施尚未构建。请勿在您依赖的实例上使用。请继续按备份文档所述恢复数据库和根密钥托管文件。
