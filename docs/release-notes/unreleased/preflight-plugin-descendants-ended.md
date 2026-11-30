---
section: whats-new
---

## en

- **On Linux, nothing a credential plugin starts outlives the install preflight's advisory checks.** When the terminal UI's existing-cluster checks run a kubeconfig exec credential plugin, a process the plugin started that left its session and cleared its environment used to keep running after the check. It is now ended with the rest of the plugin's processes, when the plugin exits, when the check is stopped, and when `dcctl` itself is ended. On macOS, a process that a plugin starts in a session of its own can still outlive the check, as before.

## es

- **En Linux, nada de lo que inicia un plugin de credenciales sobrevive a las comprobaciones orientativas de la verificación previa de la instalación.** Cuando las comprobaciones de clúster existente de la interfaz de terminal ejecutan un plugin de credenciales exec del kubeconfig, un proceso iniciado por el plugin que abandonaba su sesión y vaciaba su entorno seguía en ejecución después de la comprobación. Ahora se termina junto con el resto de los procesos del plugin: cuando el plugin sale, cuando se detiene la comprobación y cuando se termina el propio `dcctl`. En macOS, un proceso que un plugin inicia en una sesión propia todavía puede sobrevivir a la comprobación, como hasta ahora.

## zh-CN

- **在 Linux 上，凭据插件启动的任何进程都不会在安装预检的建议性检查结束后继续运行。** 终端界面的现有集群检查运行 kubeconfig 的 exec 凭据插件时，插件启动的某个进程如果脱离了自己的会话并清空了环境变量，以前会在检查结束后继续运行。现在，无论是插件退出、检查被停止，还是 `dcctl` 本身被终止，该进程都会与插件的其余进程一起结束。在 macOS 上，插件在独立会话中启动的进程仍可能在检查结束后继续运行，与之前相同。
