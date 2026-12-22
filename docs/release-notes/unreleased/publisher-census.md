---
section: before-upgrade
---

## en

- **Writer inventory.** The writer inventory stays off in supported installations. `dcctl` rejects both `true` and `false` for `claimReadinessCensus.enabled` in `--values` files. Omit the key. An existing census requires Kubernetes 1.30 or newer and permission to manage the Role and RoleBinding in `kube-node-lease`. A separate broker login reads topology reports. Run upgrades without `--skip-infrastructure` to remove those grants when retiring a census. Enforcement stays off.

## es

- **Inventario de escritores.** El inventario de escritores permanece desactivado en las instalaciones compatibles. `dcctl` rechaza tanto `true` como `false` para `claimReadinessCensus.enabled` en los archivos de `--values`. Omite la clave. Un inventario existente requiere Kubernetes 1.30 o posterior y permisos para gestionar el Role y el RoleBinding en `kube-node-lease`. Una cuenta independiente del bróker lee los informes de topología. Al retirar el inventario, ejecuta la actualización sin `--skip-infrastructure` para revocar esos permisos. La aplicación de las reglas sigue desactivada.

## zh-CN

- **写入者清单。** 受支持的安装方式下，写入者清单保持关闭。在 `--values` 文件中，无论将 `claimReadinessCensus.enabled` 设为 `true` 还是 `false`，`dcctl` 都会拒绝。请省略该键。现有清单要求 Kubernetes 1.30 或更高版本，并要求部署身份有权管理 `kube-node-lease` 中的 Role 和 RoleBinding。独立的消息代理账户负责读取拓扑报告。停用清单时，升级命令应省略 `--skip-infrastructure`，以便撤销这些权限。强制执行仍处于关闭状态。
