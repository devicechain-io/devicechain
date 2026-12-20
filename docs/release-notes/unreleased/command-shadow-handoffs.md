---
section: before-upgrade
---

## en

- Command delivery now registers each process once at startup in the database it already requires. If the insert fails, that replica cannot start, become ready or deliver commands. A crash or an unconfirmed broker send can leave a record that blocks future activation for all tenants. SHADOW delivery continues on healthy replicas. Claim enforcement remains disabled. The chart now sets `DC_POD_NAME`, `DC_NODE_NAME` and `DC_COMMAND_RELEASE` for command delivery. Entries with these names in `functionalAreas.command-delivery.extraEnv` are ignored and can be removed.

## es

- El servicio de entrega de comandos registra cada proceso al arrancar en la base de datos que ya necesita. Si falla la inserción, esa réplica no puede arrancar, declararse lista ni entregar comandos. Una caída o un envío al intermediario sin confirmar puede dejar un registro que bloquee la activación futura para todos los inquilinos. Las réplicas sanas siguen entregando comandos en modo SHADOW. La aplicación de las reglas de control sigue desactivada. El chart define ahora `DC_POD_NAME`, `DC_NODE_NAME` y `DC_COMMAND_RELEASE` para el servicio de entrega de comandos. Las entradas con esos nombres en `functionalAreas.command-delivery.extraEnv` se ignoran y se pueden eliminar.

## zh-CN

- 命令投递服务现在会在启动时向原本就依赖的数据库登记每个进程，每个进程只登记一次。如果写入失败，该副本将无法启动、就绪或投递命令。进程崩溃或消息代理未确认发送时，遗留的登记记录可能会阻止所有租户今后启用声明强制执行功能。健康的副本会继续以 SHADOW 模式投递命令。声明强制执行功能仍处于关闭状态。Chart 现在会为命令投递服务设置 `DC_POD_NAME`、`DC_NODE_NAME` 和 `DC_COMMAND_RELEASE`。`functionalAreas.command-delivery.extraEnv` 中使用这些名称的条目会被忽略，可以删除。
