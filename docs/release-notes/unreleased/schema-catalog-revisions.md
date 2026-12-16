---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Tenant and tier revisions.** The upgrade adds a `revision` column to both tables. Existing rows and rows inserted by older pods during the rollout start at `1`.

## es

- **Revisiones de inquilinos y niveles.** La actualización añade la columna `revision` a ambas tablas. Tanto las filas existentes como las que inserten los pods antiguos durante la actualización parten del valor `1`.

## zh-CN

- **租户和套餐版本号。** 升级会在租户表和套餐表中新增 `revision` 列。现有记录及滚动升级期间由旧版 Pod 插入的记录，初始版本号均为 `1`。
