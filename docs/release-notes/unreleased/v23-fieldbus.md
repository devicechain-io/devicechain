---
section: whats-new
---

## en

- Preview: the edge agent can read Modbus TCP equipment on the site's own network and store the readings as measurements of the devices behind it. It only reads and never writes to equipment. It is off by default. The site's own file (`industrialReads`) lists the exact addresses, registers and devices that may be used, and the platform sends the plan that says what to read; a plan that asks for anything else is refused. A file named `industrial-reads.stop` in the agent's store directory stops all reading. Add `industrialReads` only after the agent is upgraded: an older agent does not start with it. See [Read Modbus equipment](./edge-services.md#read-equipment).

## es

- Versión preliminar: el agente de borde puede leer equipos Modbus TCP de la propia red de la planta y guardar las lecturas como mediciones de los dispositivos que tiene detrás. Solo lee y nunca escribe en los equipos. Está desactivado por defecto. El archivo de la propia planta (`industrialReads`) enumera las direcciones exactas, los registros y los dispositivos que se pueden usar, y la plataforma envía el plan que dice qué leer; se rechaza cualquier plan que pida otra cosa. Un archivo llamado `industrial-reads.stop` en el directorio de almacenamiento del agente detiene todas las lecturas. Añade `industrialReads` solo después de actualizar el agente: un agente anterior no arranca con ese ajuste. Consulta [Leer equipos Modbus](./edge-services.md#read-equipment).

## zh-CN

- 预览：边缘代理可以读取站点自有网络中的 Modbus TCP 设备，并将读数存储为代理后方设备的测量值。它只读取，从不向设备写入。该功能默认关闭。站点自己的配置文件（`industrialReads`）列出允许使用的确切地址、寄存器和设备，平台下发说明要读取什么的计划；超出该清单的计划会被拒绝。在代理的存储目录中创建名为 `industrial-reads.stop` 的文件，即可停止所有读取。请在升级代理之后再添加 `industrialReads`：旧版代理带有该设置时无法启动。参见[读取 Modbus 设备](./edge-services.md#read-equipment)。
