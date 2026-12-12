---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Safer cluster lock takeovers.** `dcctl install` and `dcctl upgrade` recheck the cluster lock when retrying database setup and before each alert-routing publication. Cleanup checks the identity and revision of the objects it removes, and upgrade finalization preserves a concurrent teardown. Saved-plan cleanup failures now produce a warning while preserving the upgrade result.

## es

- **Transferencias más seguras del bloqueo del clúster.** `dcctl install` y `dcctl upgrade` vuelven a comprobar el bloqueo del clúster al reintentar la configuración de la base de datos y antes de cada publicación de rutas de alertas. La limpieza verifica la identidad y la revisión de los objetos que elimina, y la finalización de la actualización respeta una eliminación de la instancia en curso. Si falla la limpieza del plan guardado, se muestra una advertencia y se conserva el resultado de la actualización.

## zh-CN

- **更安全的集群锁接管。** `dcctl install` 和 `dcctl upgrade` 会在重试数据库设置时以及每次发布告警路由前重新确认集群锁。清理操作会核对待删除对象的身份和版本，升级收尾也会保留并发销毁的状态。清理已保存的计划失败时会发出警告，同时保留升级结果。
