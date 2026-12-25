---
section: whats-new
order: 554
---

## en

- **Fleet observer changes use the dcctl cluster lock.** Install, upgrade and uninstall report who holds an active lock. Upgrade and uninstall stop if the Helm release changed after it was checked. On a new management cluster, dcctl creates the operator namespace to store the lock. An account that cannot create the operator namespace gets a warning and continues without the lock.

## es

- **Los cambios del observador de flota usan el bloqueo de clúster de dcctl.** La instalación, la actualización y la desinstalación indican quién tiene el bloqueo activo. La actualización y la desinstalación se detienen si el release de Helm cambió después de la comprobación. En un clúster de gestión nuevo, dcctl crea el espacio de nombres del operador para guardar el bloqueo. Una cuenta que no puede crear el espacio de nombres del operador recibe una advertencia y continúa sin el bloqueo.

## zh-CN

- **舰队观察器的变更使用 dcctl 集群锁。** 安装、升级和卸载会报告当前的锁持有者。如果 Helm 发布在检查后发生变化，升级和卸载会停止。在新的管理集群中，dcctl 会创建 Operator 命名空间来保存锁。无法创建 Operator 命名空间的账户会收到警告，并在没有锁的情况下继续。
