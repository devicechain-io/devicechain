---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Facet key type checks.** Changing a facet key's type looks for existing values without scanning attributes with NULL values. During upgrade, device management pauses attribute writes while PostgreSQL scans the attribute table and indexes one lookup row for each non-NULL, non-deleted SHARED attribute. The pause depends on the size of the table, the number of lookup rows, and database throughput.

## es

- **Comprobación del tipo de las claves de faceta.** Al cambiar el tipo de una clave de faceta, se buscan valores existentes sin recorrer los atributos con valores NULL. Durante la actualización, la gestión de dispositivos pausa las escrituras de atributos mientras PostgreSQL recorre la tabla de atributos e indexa una fila de consulta por cada atributo SHARED no eliminado con valor distinto de NULL. La duración de la pausa depende del tamaño de la tabla, del número de filas de consulta y del rendimiento de la base de datos.

## zh-CN

- **分面键类型检查。** 更改分面键类型时，系统会查找现有值，无需扫描值为 NULL 的属性。升级期间，设备管理服务会暂停属性写入，PostgreSQL 将扫描属性表，并为每个值非 NULL 且未删除的 SHARED 属性建立一条带索引的查询记录。暂停时长取决于表的大小、查询记录数和数据库吞吐量。
