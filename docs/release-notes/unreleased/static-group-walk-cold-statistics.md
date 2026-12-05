---
section: whats-new
---

## en

- **A large static group can be targeted right after it is imported.** Fleet target snapshots and the target pages of a group command read a static group's members in two simple steps (the group's member ids, then those devices) instead of one combined query. Before, a group of tens of thousands of devices imported in bulk and targeted before the database had refreshed its table statistics could get a query plan that compared every device with every member link, so the snapshot or the command never finished. The pages, their order and the cursors are unchanged.

## es

- **Un grupo estático grande puede usarse como destino justo después de importarlo.** Las instantáneas de destino de la flota y las páginas de destino de un comando de grupo leen los miembros de un grupo estático en dos pasos sencillos (los identificadores de los miembros del grupo y, después, esos dispositivos) en lugar de una única consulta combinada. Antes, un grupo de decenas de miles de dispositivos importado de forma masiva y usado como destino antes de que la base de datos actualizara las estadísticas de sus tablas podía recibir un plan de consulta que comparaba cada dispositivo con cada vínculo de pertenencia, de modo que la instantánea o el comando no terminaban nunca. Las páginas, su orden y los cursores no cambian.

## zh-CN

- **大型静态分组在导入后即可立即作为目标。** 舰队目标快照和分组命令的目标分页现在分两个简单步骤读取静态分组的成员（先读取分组的成员 ID，再读取这些设备），而不再使用一条组合查询。此前，批量导入的数万台设备的分组如果在数据库刷新表统计信息之前就被作为目标，可能得到一个将每台设备与每条成员关系逐一比较的查询计划，导致快照或命令永远无法完成。分页内容、顺序和游标均保持不变。
