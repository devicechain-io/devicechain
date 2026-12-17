---
section: before-upgrade
---

## en

Striped counters for snapshot bulk changes are off by default. Leave `DC_FLEET_STRIPED_ACCOUNTING` unset until **every device-management replica runs this release** and no older process can access the database. Then, on installations with the 100k snapshot preview enabled, set it to `true` to use stripes for new snapshot plans after the pod census converges. Each new snapshot plan then checks the running pods again and is refused, with nothing created, if any of them is from another release. That check cannot see an older pod that starts just after it, or an older process that runs outside the cluster, and an older process would read zero counts for a striped operation. Never start an older release against this database once the setting has been on. Existing operations keep their original counters, even if you later turn the setting off. Explicit device lists always use the original counters.

## es

Los contadores particionados para cambios masivos con instantáneas están desactivados de forma predeterminada. Deje `DC_FLEET_STRIPED_ACCOUNTING` sin definir hasta que **todas las réplicas de device-management ejecuten esta versión** y ningún proceso anterior pueda acceder a la base de datos. Si ha activado la vista previa de instantáneas de 100 000 dispositivos, establezca entonces el valor en `true` para usar particiones en los nuevos planes de instantáneas una vez que converja el censo de pods. Cada nuevo plan de instantánea vuelve entonces a comprobar los pods en ejecución y se rechaza, sin crear nada, si alguno es de otra versión. Esa comprobación no puede ver un pod anterior que se inicie justo después ni un proceso anterior que se ejecute fuera del clúster, y un proceso anterior leería contadores a cero en una operación particionada. No inicie nunca una versión anterior contra esta base de datos una vez que la opción haya estado activada. Las operaciones existentes conservan sus contadores aunque desactive la opción más adelante. Las listas explícitas de dispositivos siempre usan los contadores originales.

## zh-CN

基于快照的批量变更默认不启用分片计数器。在**所有 device-management 副本均运行此版本**且旧版进程均无法访问数据库之前，请勿设置 `DC_FLEET_STRIPED_ACCOUNTING`。此后，如果已启用 10 万设备快照预览功能，可将该变量设为 `true`。Pod 清点结果稳定后，新建的快照计划将使用分片计数器。每次新建快照计划时都会再次检查正在运行的 Pod，只要其中有其他版本，就会拒绝该计划，且不会创建任何内容。该检查无法发现在其之后才启动的旧版 Pod，也无法发现在集群之外运行的旧版进程，而旧版进程读取分片操作时得到的计数为零。一旦启用过该选项，切勿再让旧版本连接此数据库。即使稍后关闭该选项，已有操作也会保留原来的计数器。显式设备列表始终使用原有的计数器。
