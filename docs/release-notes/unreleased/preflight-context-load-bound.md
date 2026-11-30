---
section: whats-new
---

## en

- **Bounded installer context checks.** A kubeconfig on an unavailable mount now leaves a visible unresolved required check instead of keeping preflight running indefinitely. Exit cancels the wait promptly, and Recheck starts no additional load while the original read is still blocked. Once the mount recovers, Recheck can load the contexts again. Until it does, Continue stays disabled for a local install too, and choosing another context waits for the same bounded load instead of freezing the screen.

## es

- **Comprobaciones de contextos del instalador con espera limitada.** Un kubeconfig en un montaje no disponible ahora deja visible una comprobación obligatoria sin resolver, en lugar de mantener las comprobaciones previas en ejecución indefinidamente. Salir cancela la espera de inmediato, y Recheck no inicia otra carga mientras la lectura original siga bloqueada. Cuando el montaje se recupera, Recheck puede volver a cargar los contextos. Hasta entonces, Continue sigue desactivado también en una instalación local, y elegir otro contexto espera a la misma carga con límite en lugar de congelar la pantalla.

## zh-CN

- **安装程序的上下文检查有了等待上限。** 当 kubeconfig 位于不可用的挂载点上时，预检现在会显示一项未解决的必需检查，而不再无限期地运行。退出会立即取消等待；在原来的读取仍被阻塞时，Recheck 不会再发起新的加载。挂载点恢复后，Recheck 可以重新加载上下文。在此之前，本地安装同样无法点击 Continue；选择其他上下文时也会等待同一个有上限的加载，而不会使界面卡住。
