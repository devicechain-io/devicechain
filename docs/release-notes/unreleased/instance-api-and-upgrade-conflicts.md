---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **The operator uses the v1 Instance API.** For a `dcctl`-managed upgrade, run this release's `dcctl install` before upgrading instances. The operator now watches Instances and writes their status through `core.devicechain.io/v1`. Both API versions remain served; the same `dcctl install` switches new Instance writes to `v1` storage.
- **Concurrent Instance edits during an upgrade.** On a conflict, `dcctl upgrade` retries its write using a fresh Instance declaration, preserving unrelated edits. If conflicts persist, the Instance is deleted or replaced, or its image source, profile or extra areas change, the command stops. Rerun the upgrade to start with a fresh read.

## es

- **El operador usa la API v1 de Instance.** En una actualización gestionada por `dcctl`, ejecuta el `dcctl install` de esta versión antes de actualizar las instancias. El operador ahora observa los objetos Instance y escribe su estado mediante `core.devicechain.io/v1`. Ambas versiones de la API siguen disponibles; ese mismo `dcctl install` cambia las nuevas escrituras de Instance al almacenamiento `v1`.
- **Cambios simultáneos en una Instance durante una actualización.** Si hay un conflicto, `dcctl upgrade` reintenta la escritura tras volver a leer la declaración de la Instance y conserva los cambios ajenos a la actualización. Si los conflictos persisten, la Instance se elimina o se reemplaza, o cambian su origen de imagen, su perfil o sus áreas adicionales, el comando se detiene. Vuelve a ejecutar la actualización para empezar con una nueva lectura.

## zh-CN

- **Operator 使用 v1 版 Instance API。** 对于由 `dcctl` 管理的升级，请在升级实例前运行本版本的 `dcctl install`。Operator 现在通过 `core.devicechain.io/v1` 监视 Instance 并写入其状态。两个 API 版本均继续提供服务；同一次 `dcctl install` 会将 Instance 的新写入切换到 `v1` 存储。
- **升级期间并发修改 Instance。** 发生冲突时，`dcctl upgrade` 会重新读取 Instance 声明后重试写入，并保留与本次升级无关的编辑。如果冲突持续，Instance 被删除或替换，或者其镜像来源、配置档或额外区域发生变化，该命令会停止。请重新运行升级，以便从重新读取声明开始。
