---
section: before-upgrade
---

## en

- **Fleet provider Preview.** Before upgrading, check that `DC_PROVIDER_CLUSTER_READERS`, if set, names a file containing a JSON array. Each entry must contain exactly `project`, `clusterId` and `kubeconfig`, each once with a nonblank string. An invalid entry or kubeconfig now stops startup before any reader starts. Newer providers can also plan adoption of Instances running v1.15.0 or v1.16.0. Instance creation and operation execution remain unavailable in this build.

## es

- **Versión preliminar del proveedor de flota.** Antes de actualizar, si se ha definido `DC_PROVIDER_CLUSTER_READERS`, compruebe que apunta a un archivo con un arreglo JSON. Cada entrada debe contener solo `project`, `clusterId` y `kubeconfig`, una vez cada uno y con texto que no esté en blanco. Si una entrada o un kubeconfig no es válido, el proveedor se detiene antes de iniciar los lectores. Los proveedores más recientes también pueden planificar la adopción de instancias con v1.15.0 o v1.16.0. La creación de instancias y la ejecución de operaciones siguen sin estar disponibles en esta compilación.

## zh-CN

- **集群管理提供程序预览版。** 升级前，如果设置了 `DC_PROVIDER_CLUSTER_READERS`，请确认它指向包含 JSON 数组的文件。每个条目只能包含 `project`、`clusterId` 和 `kubeconfig`，每个字段必须出现一次，值必须为非空白字符串。如果条目或 kubeconfig 无效，提供程序会在启动任何读取器之前停止启动。较新版本的提供程序还可以为运行 v1.15.0 或 v1.16.0 的实例制定纳管计划。在此构建中，创建实例和执行操作仍不可用。
