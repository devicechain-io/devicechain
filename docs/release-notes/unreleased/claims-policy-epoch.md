---
section: before-upgrade
---

## en

- **Admission policy during upgrades.** The upgrade installs a database guard. If the database already has an unfinished activation, it rejects operator changes to that tenant’s policy and the instance default, including writes from older replicas. Other tenants can continue in SHADOW. Status can report `POLICY_CHANGED` if either revision has changed. Enforcement and recovery that requires the owning services are unavailable in this build, even after every replica has upgraded.

## es

- **Política de admisión durante la actualización.** La actualización instala una protección en la base de datos. Si ya hay una activación sin terminar, la base de datos rechaza los cambios del operador en la política de ese inquilino y en la política predeterminada de la instancia, incluidas las escrituras de réplicas anteriores. Los demás inquilinos pueden seguir en SHADOW. El estado puede indicar `POLICY_CHANGED` si cambió alguna de las dos revisiones. La aplicación de las reglas y la recuperación que requiere los servicios responsables siguen sin estar disponibles en esta versión, incluso después de actualizar todas las réplicas.

## zh-CN

- **升级期间的准入策略。** 升级会在数据库中安装保护机制。如果数据库中已有未完成的激活，数据库会拒绝操作员更改该租户策略或实例默认策略，包括来自旧版副本的写入。其他租户仍可使用 SHADOW 模式。任一修订号发生变化时，状态可能显示 `POLICY_CHANGED`。即使所有副本都完成升级，此版本仍无法强制执行控制规则，也无法执行需要负责服务参与的恢复。
