---
section: whats-new
---

## en

- **Database credentials.** On bootstrap and upgrade, dcctl stages six inactive roles for serving, migrations and tenant purge in Device Management and Command Delivery. Existing pods keep their login. To rotate one staged password, delete only its Secret in the instance namespace and run `dcctl upgrade`. Secret names follow `dci-<instance>-rdb-<area>-<purpose>`, with `dm` or `cd` and `serve`, `migrate` or `purge`.

## es

- **Credenciales de base de datos.** Al inicializar o actualizar la instancia, dcctl prepara seis roles inactivos para atender solicitudes, ejecutar migraciones y purgar inquilinos en Device Management y Command Delivery. Los pods conservan su acceso actual. Para rotar una de las contraseñas preparadas, elimina solo su Secret del espacio de nombres de la instancia y ejecuta `dcctl upgrade`. Los nombres siguen el patrón `dci-<instance>-rdb-<area>-<purpose>`, con `dm` o `cd` y `serve`, `migrate` o `purge`.

## zh-CN

- **数据库凭据。** dcctl 在初始化和升级时为设备管理和命令投递各预置三个未启用的角色，分别用于处理请求、执行迁移和清除租户数据。现有 Pod 继续使用原有账号。要轮换其中一个预置密码，请仅删除实例命名空间中对应的 Secret，然后运行 `dcctl upgrade`。Secret 名称格式为 `dci-<instance>-rdb-<area>-<purpose>`，其中区域为 `dm` 或 `cd`，用途为 `serve`、`migrate` 或 `purge`。
