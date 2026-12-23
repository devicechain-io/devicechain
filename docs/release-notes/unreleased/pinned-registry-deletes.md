---
section: whats-new
---

## en

- In v1.18, operators or automation could lose a newly created type (asset, area, customer or relationship) or maintenance window if two deletes overlapped and the token was reused before the slower delete finished. In this rare race, the slower request now returns `false` and leaves the replacement intact once all device-management pods have been upgraded.

## es

- En la versión 1.18, los operadores o las automatizaciones podían perder un tipo de activo, área, cliente o relación recién creado, o una ventana de mantenimiento nueva, si dos eliminaciones coincidían y se reutilizaba el token antes de que terminara la más lenta. En este caso poco frecuente, una vez actualizados todos los pods de gestión de dispositivos, la solicitud más lenta devuelve `false` y conserva el nuevo registro.

## zh-CN

- 在 v1.18 中，如果运维人员或自动化程序同时发起两次删除请求，并在较慢的请求完成前复用同一令牌，就可能误删新建的资产类型、区域类型、客户类型、关系类型或维护窗口。所有设备管理 Pod 升级后，遇到这种罕见的情况时，较慢的请求会返回 `false` 并保留新记录。
