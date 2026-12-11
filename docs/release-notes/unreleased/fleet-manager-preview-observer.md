---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **FleetManager (Preview): an opt-in observer in the operator.** The operator binary gains a `--fleet-manager` mode and a cluster-scoped `FleetManager` kind in `core.devicechain.io/v1alpha1`. In this mode the operator only watches `FleetManager` resources and logs each one it observes; it acts on nothing. The mode cannot be combined with `--executor`. The default operator manifests install neither the CRD nor the mode, so an instance you install or upgrade is unaffected unless you deploy them yourself.

## es

- **FleetManager (Preview): un observador opcional en el operador.** El binario del operador incorpora un modo `--fleet-manager` y un tipo `FleetManager` de ámbito de clúster en `core.devicechain.io/v1alpha1`. En este modo el operador solo vigila los recursos `FleetManager` y registra cada uno que observa; no actúa sobre nada. El modo no se puede combinar con `--executor`. Los manifiestos predeterminados del operador no instalan ni la CRD ni el modo, por lo que una instancia que instale o actualice no se ve afectada salvo que los despliegue usted mismo.

## zh-CN

- **FleetManager（预览）：Operator 中可选启用的观察器。** Operator 二进制新增 `--fleet-manager` 模式，以及 `core.devicechain.io/v1alpha1` 中集群范围的 `FleetManager` 类型。在此模式下，Operator 仅监视 `FleetManager` 资源并记录观察到的每个资源，不执行任何操作。该模式不能与 `--executor` 同时使用。默认的 Operator 清单既不安装该 CRD，也不启用该模式，因此除非您自行部署，否则您安装或升级的实例不受影响。
