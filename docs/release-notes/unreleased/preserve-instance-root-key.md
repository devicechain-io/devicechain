---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Keep the deployed instance root key.** The chart needs a cluster connection to compare the deployed copies. Argo CD, `helm template | kubectl apply`, and client-side `--dry-run` skip that check. The chart and dcctl create the dedicated Secret as immutable, so Kubernetes rejects changes to its key even when applying an offline render. Switch from an inline key to an external root-key Secret with dcctl or cluster-connected Helm. An offline switch can drop the legacy copy needed by v1.11 pods. If Helm still manages the instance config, keep the original inline value. Keep self-managed `instance-runtime` documents free of `infrastructure.secrets.rootKey` and remove references to the dedicated key or legacy `instance` from `extraEnv` in areas that do not use the root key. Escrow verification refuses to certify recovery when the deployed copies disagree.

## es

- **Conserva la clave raíz desplegada de la instancia.** El chart necesita conectarse al clúster para comparar las copias desplegadas. Argo CD, `helm template | kubectl apply` y `--dry-run` del lado del cliente omiten esa comprobación. El chart y dcctl crean el Secret dedicado como inmutable, por lo que Kubernetes rechaza los cambios de su clave incluso al aplicar manifiestos generados sin conexión. Usa dcctl o Helm con conexión al clúster para pasar de una clave en línea a un Secret de clave raíz externo. Un cambio sin conexión puede eliminar la copia anterior que necesitan los pods de v1.11. Si Helm aún administra la configuración de la instancia, conserva el valor en línea original. Omite `infrastructure.secrets.rootKey` en los documentos `instance-runtime` administrados por tu cuenta y elimina de `extraEnv` las referencias a la clave dedicada o a la entrada anterior `instance` en las áreas que no usan la clave raíz. La verificación de custodia rechaza certificar la recuperación si las copias desplegadas difieren.

## zh-CN

- **保留实例已部署的根密钥。** Chart 需要连接到集群才能比较已部署的密钥副本。Argo CD、`helm template | kubectl apply` 和客户端 `--dry-run` 都会跳过这项检查。Chart 和 dcctl 创建的专用 Secret 不可变，因此即使应用的是离线渲染的清单，Kubernetes 也会拒绝修改其中的密钥。请使用 dcctl 或连接到集群的 Helm 从内联密钥切换到外部根密钥 Secret。离线切换可能会删除 v1.11 Pod 所需的旧版副本。如果实例配置仍由 Helm 管理，请保留原来的内联值。请从自行管理的 `instance-runtime` 文档中移除 `infrastructure.secrets.rootKey`，并从无需根密钥的功能区的 `extraEnv` 中移除对专用密钥或旧版 `instance` 条目的引用。如果已部署的两份密钥不一致，托管验证将拒绝确认可恢复性。
