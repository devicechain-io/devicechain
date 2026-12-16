---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Bulk change history.** The upgrade builds `ix_fleet_operation_lines_lock_order` on retained bulk change lines. Writes to that table pause while the index builds. Allow extra time if you keep a large history.

## es

- **Historial de cambios masivos.** Durante la actualización se crea el índice `ix_fleet_operation_lines_lock_order` sobre las líneas de cambios masivos que se conservan. Mientras se crea, las escrituras en esa tabla quedan en espera. Reserva más tiempo si el historial es extenso.

## zh-CN

- **批量变更历史记录。** 升级时会为保留的批量变更明细创建索引 `ix_fleet_operation_lines_lock_order`。创建索引期间，对该表的写入需要等待。历史记录较多时，请预留更长的升级时间。
