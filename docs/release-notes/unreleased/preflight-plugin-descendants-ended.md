---
section: whats-new
---

## en

- **On Linux, the install preflight's advisory checks clean up what a credential plugin leaves running.** When the terminal UI's existing-cluster checks run a kubeconfig exec credential plugin, a process the plugin started that left its session and cleared its environment used to keep running after the check. Such processes are now ended with the rest of the plugin's processes when the plugin exits, when the check is stopped, and when `dcctl` itself is ended. The cleanup has a time limit of about a second. If it cannot confirm that everything has ended, because that time ran out or because the process doing the cleanup was itself killed, the check reports the plugin as failed rather than as a clean run, and a leftover process can still be running. On macOS there is no such cleanup: a process that a plugin starts in a session of its own can outlive the check, as before.

## es

- **En Linux, las comprobaciones orientativas de la verificación previa de la instalación limpian lo que un plugin de credenciales deja en ejecución.** Cuando las comprobaciones de clúster existente de la interfaz de terminal ejecutan un plugin de credenciales exec del kubeconfig, un proceso iniciado por el plugin que abandonaba su sesión y vaciaba su entorno seguía en ejecución después de la comprobación. Ahora esos procesos se terminan junto con el resto de los procesos del plugin cuando el plugin sale, cuando se detiene la comprobación y cuando se termina el propio `dcctl`. La limpieza tiene un límite de tiempo de aproximadamente un segundo. Si no puede confirmar que todo ha terminado, porque se agotó ese tiempo o porque el propio proceso que hace la limpieza fue terminado, la comprobación informa de que el plugin falló en lugar de darlo por una ejecución limpia, y un proceso restante puede seguir en ejecución. En macOS no hay esta limpieza: un proceso que un plugin inicia en una sesión propia puede sobrevivir a la comprobación, como hasta ahora.

## zh-CN

- **在 Linux 上，安装预检的建议性检查会清理凭据插件遗留的进程。** 终端界面的现有集群检查运行 kubeconfig 的 exec 凭据插件时，插件启动的某个进程如果脱离了自己的会话并清空了环境变量，以前会在检查结束后继续运行。现在，在插件退出、检查被停止或 `dcctl` 本身被终止时，这类进程会与插件的其余进程一起结束。清理有大约一秒的时间限制。如果清理无法确认所有进程都已结束（因为时间用完，或者执行清理的进程本身被终止），检查会将该插件报告为失败，而不是视为一次干净的运行，此时遗留的进程仍可能在运行。macOS 上没有这种清理：插件在独立会话中启动的进程仍可能在检查结束后继续运行，与之前相同。
