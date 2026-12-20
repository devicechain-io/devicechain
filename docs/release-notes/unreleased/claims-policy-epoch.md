---
section: before-upgrade
---

## en

- **Admission policy during upgrades.** While an activation is open, the database rejects changes to that tenant’s policy and the instance default, including changes from older replicas. Other tenants can continue in SHADOW. If an earlier write changed either revision, activation status reports `POLICY_CHANGED`. Activation and recovery require all user-management, device-management and command-delivery replicas to finish upgrading. Enforcement remains disabled in this build.

## es

- **Política de admisión durante la actualización.** Mientras haya una activación abierta, la base de datos rechaza los cambios en la política de ese inquilino y en la política predeterminada de la instancia, incluso si proceden de réplicas anteriores. Los demás inquilinos pueden seguir en SHADOW. Si una escritura anterior cambió alguna de las dos revisiones, el estado de activación indica `POLICY_CHANGED`. La activación y la recuperación requieren que todas las réplicas de user-management, device-management y command-delivery hayan terminado de actualizarse. La aplicación de la política sigue deshabilitada en esta compilación.

## zh-CN

- **升级期间的准入策略。** 激活尚未结束时，数据库会拒绝对该租户策略和实例默认策略的更改，包括来自旧版副本的更改。其他租户仍可使用 SHADOW 模式。如果先前的写入更改了任一策略的修订号，激活状态会显示 `POLICY_CHANGED`。激活和恢复都需要先完成所有 user-management、device-management 和 command-delivery 副本的升级。此构建仍未启用强制执行。
