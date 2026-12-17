---
section: before-upgrade
---

## en

Striped counters for snapshot bulk changes are off by default. Leave `DC_FLEET_STRIPED_ACCOUNTING` unset until **every device-management replica runs this release** and no older process can access the database. Then, on installations with the 100k snapshot preview enabled, set it to `true` to use stripes for new snapshot plans after the pod census converges. Existing operations keep their original counters, even if you later turn the setting off. Explicit device lists always use the original counters.

## es

Los contadores particionados para cambios masivos con instantáneas están desactivados de forma predeterminada. Deje `DC_FLEET_STRIPED_ACCOUNTING` sin definir hasta que **todas las réplicas de device-management ejecuten esta versión** y ningún proceso anterior pueda acceder a la base de datos. Si ha activado la vista previa de instantáneas de 100 000 dispositivos, establezca entonces el valor en `true` para usar particiones en los nuevos planes de instantáneas una vez que converja el censo de pods. Las operaciones existentes conservan sus contadores aunque desactive la opción más adelante. Las listas explícitas de dispositivos siempre usan los contadores originales.

## zh-CN

基于快照的批量变更默认不启用分片计数器。在**所有 device-management 副本均运行此版本**且旧版进程均无法访问数据库之前，请勿设置 `DC_FLEET_STRIPED_ACCOUNTING`。此后，如果已启用 10 万设备快照预览功能，可将该变量设为 `true`。Pod 清点结果稳定后，新建的快照计划将使用分片计数器。即使稍后关闭该选项，已有操作也会保留原来的计数器。显式设备列表始终使用原有的计数器。
