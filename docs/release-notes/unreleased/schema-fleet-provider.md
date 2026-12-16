---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Fleet provider database.** The upgrade adds `provider_instance_operation_deliveries` to track delivery attempts. A foreign key links each record to its dispatch. This migration does not enable operation execution.

## es

- **Base de datos del proveedor de flota.** La actualización añade la tabla `provider_instance_operation_deliveries` para registrar los intentos de entrega. Una clave foránea vincula cada registro con la orden de envío correspondiente. La migración no habilita la ejecución de operaciones.

## zh-CN

- **舰队提供方数据库。** 升级会新增 `provider_instance_operation_deliveries` 表，用于跟踪投递尝试。每条记录通过外键关联相应的调度记录。此次迁移不会启用操作执行功能。
