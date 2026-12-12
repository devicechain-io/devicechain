---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Failed-event replay validation.** `dcctl replay preflight` reports a blocker if a workload that needs only `instance-runtime` can read `rootKey` from the dedicated `dci-<id>-root-key` Secret through a volume or an environment variable. Replay manifest verification also rejects signed approval statements with duplicate JSON keys, including keys that match under Unicode case folding.

## es

- **Validación de la reproducción de eventos fallidos.** `dcctl replay preflight` informa de un bloqueo si una carga de trabajo que solo necesita `instance-runtime` puede leer `rootKey` del Secret dedicado `dci-<id>-root-key` mediante un volumen o una variable de entorno. Al verificar el manifiesto de reproducción, también se rechazan las declaraciones de aprobación firmadas que contienen claves JSON duplicadas, incluidas las que coinciden al aplicar las reglas de Unicode para comparar sin distinguir mayúsculas y minúsculas.

## zh-CN

- **失败事件重放验证。** 如果只需要 `instance-runtime` 的工作负载可以通过卷或环境变量读取专用 Secret `dci-<id>-root-key` 中的 `rootKey`，`dcctl replay preflight` 就会报告阻塞项。验证重放清单时，如果已签名的批准声明包含重复的 JSON 键，也会被拒绝。按 Unicode 大小写折叠规则处理后相同的键也视为重复。
