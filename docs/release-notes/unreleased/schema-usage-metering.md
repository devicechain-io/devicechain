---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Usage tables.** New tables store daily device inventories, completed inventory cutoffs and imported usage totals. Accepted command counts are split by writer. The new `drained_through` column records how far processing has progressed so it can resume after an interruption.

## es

- **Tablas de uso.** Las nuevas tablas guardan los inventarios diarios de dispositivos, los cierres de inventario y los totales de uso importados. Los comandos aceptados se cuentan por separado para cada proceso de escritura. La nueva columna `drained_through` indica hasta qué fecha se ha avanzado para poder reanudar el proceso si se interrumpe.

## zh-CN

- **用量统计表。** 新表用于保存每日设备盘点结果、盘点完成记录和导入的用量汇总。系统按写入方分别统计已接受的命令，并在新增的 `drained_through` 列中记录处理到的日期，以便中断后继续。
