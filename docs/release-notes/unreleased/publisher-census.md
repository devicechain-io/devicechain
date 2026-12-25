---
section: before-upgrade
---

## en

- **Writer inventory.** The writer inventory is off by default. `dcctl` now accepts `claimReadinessCensus.enabled` in `--values` files, and only that key. Turn it on before you create the tenants that should enforce control holds later. It requires Kubernetes 1.30 or newer and permission to manage the Role and RoleBinding in `kube-node-lease`. A separate broker login reads topology reports. Run upgrades without `--skip-infrastructure` to remove those grants when retiring a census.

## es

- **Inventario de escritores.** El inventario de escritores está desactivado por defecto. `dcctl` acepta ahora `claimReadinessCensus.enabled` en los archivos de `--values`, y solo esa clave. Actívalo antes de crear los inquilinos que deban aplicar las retenciones de control más adelante. Requiere Kubernetes 1.30 o posterior y permisos para gestionar el Role y el RoleBinding en `kube-node-lease`. Una cuenta independiente del bróker lee los informes de topología. Al retirar el inventario, ejecuta la actualización sin `--skip-infrastructure` para revocar esos permisos.

## zh-CN

- **写入者清单。** 写入者清单默认关闭。`dcctl` 现在接受 `--values` 文件中的 `claimReadinessCensus.enabled`，且只接受这一个键。请先开启它，再创建以后需要强制执行控制保持的租户。它要求 Kubernetes 1.30 或更高版本，并要求部署身份有权管理 `kube-node-lease` 中的 Role 和 RoleBinding。独立的消息代理账户负责读取拓扑报告。停用清单时，升级命令应省略 `--skip-infrastructure`，以便撤销这些权限。
