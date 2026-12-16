---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Bulk change storage.** The upgrade adds triggers that track plan revisions, fields for control claims and their verdicts, and storage for posting rate limits. It clears `claim_verdict` on previously redacted lines and keeps the field empty when lines are redacted.

## es

- **Almacenamiento de cambios masivos.** La actualización añade disparadores para seguir las revisiones del plan, campos para las solicitudes de control y sus veredictos, y espacio para registrar los límites de envío. También borra el valor de `claim_verdict` en las líneas ya anonimizadas y lo elimina al anonimizar otras líneas.

## zh-CN

- **批量变更存储。** 升级会新增跟踪计划版本的触发器、记录控制权声明及判定结果的字段，以及用于控制下发速率的表。迁移会清空已脱敏明细中的 `claim_verdict` 字段，今后对明细脱敏时也会清空该字段。
