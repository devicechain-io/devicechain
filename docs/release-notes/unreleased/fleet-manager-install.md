---
section: whats-new
---

## en

- **Fleet manager install (Preview).** `dcctl fleet-manager install --kube-context <context>` puts the fleet manager on a management cluster from the `devicechain-fleet` chart carried inside `dcctl`: the `FleetManager` definition, the cluster's single `FleetManager` record, and one replica of this release's operator image, pinned by digest, that observes that record and nothing else. It holds no credentials, writes nothing and manages no instance. Re-running it upgrades the same release; `dcctl fleet-manager uninstall --kube-context <context> --yes` removes it and keeps the definition and the namespace. If you installed in a nondefault namespace, include `--namespace <namespace>` when uninstalling. The chart is not published to a chart registry in this release. Instance clusters and the operator `dcctl install` manages are unchanged. See [Fleet manager](./fleet-manager.md).

## es

- **Instalación del gestor de flota (vista previa).** `dcctl fleet-manager install --kube-context <context>` instala el gestor de flota en un clúster de gestión a partir del chart `devicechain-fleet` incluido en `dcctl`: la definición `FleetManager`, el único registro `FleetManager` del clúster y una réplica de la imagen del operador de esta versión, fijada por digest, que observa ese registro y nada más. No guarda credenciales, no escribe nada y no gestiona ninguna instancia. Ejecutarlo de nuevo actualiza la misma release; `dcctl fleet-manager uninstall --kube-context <context> --yes` lo elimina y conserva la definición y el namespace. Si elegiste otro espacio de nombres al instalarlo, indica el mismo con `--namespace <namespace>` al desinstalarlo. En esta versión el chart no se publica en un registro de charts. Los clústeres de instancias y el operador que gestiona `dcctl install` no cambian. Consulta [Gestor de flota](./fleet-manager.md).

## zh-CN

- **舰队管理器安装（预览）。** `dcctl fleet-manager install --kube-context <context>` 使用 `dcctl` 内置的 `devicechain-fleet` chart 在管理集群上安装舰队管理器：`FleetManager` 定义、集群中唯一的 `FleetManager` 记录，以及本版本 operator 镜像（按 digest 固定）的一个副本，它只观察该记录。它不持有凭据，不写入任何内容，也不管理任何实例。再次运行会升级同一个 release；`dcctl fleet-manager uninstall --kube-context <context> --yes` 会将其删除，并保留该定义和命名空间。如果安装时使用了非默认命名空间，卸载时也要通过 `--namespace <namespace>` 指定该命名空间。本版本中该 chart 不发布到 chart 仓库。实例集群以及 `dcctl install` 管理的 operator 不受影响。参见[舰队管理器](./fleet-manager.md)。
