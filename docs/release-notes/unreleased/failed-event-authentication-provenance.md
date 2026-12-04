---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Failed events now record the principal kind, target device and processing stage.** View provenance with `dcctl events failed --provenance`. Failures recorded before or during the rolling upgrade may have no provenance. Those records show `unknown` and are never eligible for replay.

## es

- **Los eventos fallidos ahora registran el tipo de identidad, el dispositivo de destino y la fase de procesamiento.** Consulta la procedencia con `dcctl events failed --provenance`. Los fallos registrados antes o durante la actualización gradual pueden carecer de procedencia. Esos registros muestran `unknown` (desconocido) y nunca cumplen los requisitos para la reproducción.

## zh-CN

- **失败事件现在会记录主体类型、目标设备和处理阶段。** 使用 `dcctl events failed --provenance` 查看来源信息。滚动升级前或升级期间记录的失败事件可能缺少来源信息。这些记录显示为 `unknown`（未知），始终不符合重放条件。
