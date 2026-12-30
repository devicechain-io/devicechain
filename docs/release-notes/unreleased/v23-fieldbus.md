---
section: whats-new
---

## en

- Preview, not finished: the edge agent is getting the ability to read equipment on the site's own network. It never writes to equipment. It is off by default, and this version has no equipment driver yet, so it refuses every reading plan. The site's own file (`industrialReads`) lists the exact addresses, registers and devices that may be used, and a plan that asks for anything else is refused. A file named `industrial-reads.stop` in the agent's store directory stops all reading. Add `industrialReads` only after the agent is upgraded: an older agent does not start with it.

## es

- Vista previa, sin terminar: el agente de borde va a poder leer equipos de la propia red del sitio. Nunca escribe en los equipos. Está desactivado de forma predeterminada y esta versión todavía no incluye ningún controlador de equipos, así que rechaza todos los planes de lectura. El archivo del propio sitio (`industrialReads`) enumera las direcciones exactas, los registros y los dispositivos que se pueden usar, y se rechaza cualquier plan que pida otra cosa. Un archivo llamado `industrial-reads.stop` en el directorio de almacenamiento del agente detiene todas las lecturas. Añade `industrialReads` solo después de actualizar el agente: un agente anterior no arranca con ese ajuste.

## zh-CN

- 预览功能，尚未完成：边缘代理将能够读取站点自有网络中的设备。它从不向设备写入。该功能默认关闭，而且此版本还没有任何设备驱动程序，因此会拒绝所有读取计划。站点自己的配置文件（`industrialReads`）列出允许使用的确切地址、寄存器和设备，超出该列表的计划会被拒绝。在代理的存储目录中创建名为 `industrial-reads.stop` 的文件，即可停止所有读取。请在升级代理之后再添加 `industrialReads`：旧版代理带有该设置时无法启动。
