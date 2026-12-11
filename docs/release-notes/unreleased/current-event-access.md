---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Event access after a device leaves a customer or group.** New events use current customer assignments and access-group memberships for live and historical visibility. Once all device-management pods from the previous release have stopped, removing an assignment or membership takes effect on the next event resolved after the change. An event already being resolved when the change commits, whose device lookup ran before it, can still carry the earlier access. The existing device lookup checks the cached access data, so warm events still need zero additional database queries. Previously recorded events keep their original access.

## es

- **Acceso a los eventos cuando un dispositivo deja de pertenecer a un cliente o grupo.** La visibilidad de los eventos nuevos, en directo y en el historial, se basa en las asignaciones a clientes y las pertenencias a grupos de acceso vigentes. Una vez detenidos todos los pods de gestión de dispositivos de la versión anterior, eliminar una asignación o pertenencia surte efecto en el siguiente evento que se resuelva tras el cambio. Un evento que ya se estaba resolviendo cuando se confirma el cambio, y cuya consulta de dispositivo se hizo antes, puede conservar el acceso anterior. La consulta de dispositivo existente comprueba los datos de acceso en caché, sin añadir consultas de base de datos cuando la caché está al día. Los eventos ya registrados conservan su acceso original.

## zh-CN

- **设备退出客户或群组后的事件访问。** 新事件在实时订阅和历史查询中的可见性取决于当前的客户分配和访问群组成员关系。旧版本的设备管理 Pod 全部停止后，移除分配或成员关系会从变更后解析的首个事件起生效。变更提交时正在解析、且设备查询发生在变更之前的事件，仍可能带有变更前的访问权限。现有的设备查询会校验缓存中的访问数据，缓存有效时无需额外查询数据库。已记录的事件保留原有的访问权限。
