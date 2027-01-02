---
section: whats-new
---

## en

- Preview: the edge agent can read Modbus TCP equipment and OPC UA servers on the site's own network and store the readings as measurements of the devices behind it. It only reads and never writes to equipment. It is off by default. The site's own file (`industrialReads`) lists the exact addresses, registers or nodes, and devices that may be used, and the platform sends the plan that says what to read; a plan that asks for anything else is refused. OPC UA connections are always signed and encrypted, and only to the server certificate the site has stored. A file named `industrial-reads.stop` in the agent's store directory stops all reading. Replace the installed agent program or image before you add `industrialReads`, even if you upgrade agents from the platform: an older installed program does not start with it. See [Read Modbus and OPC UA equipment](./edge-services.md#read-equipment).

## es

- Versión preliminar: el agente de borde puede leer equipos Modbus TCP y servidores OPC UA de la propia red de la planta y guardar las lecturas como mediciones de los dispositivos que tiene detrás. Solo lee y nunca escribe en los equipos. Está desactivado por defecto. El archivo de la propia planta (`industrialReads`) enumera las direcciones exactas, los registros o nodos, y los dispositivos que se pueden usar, y la plataforma envía el plan que dice qué leer; se rechaza cualquier plan que pida otra cosa. Las conexiones OPC UA van siempre firmadas y cifradas, y solo con el certificado de servidor que la planta tiene guardado. Un archivo llamado `industrial-reads.stop` en el directorio de almacenamiento del agente detiene todas las lecturas. Reemplaza el programa o la imagen instalados del agente antes de añadir `industrialReads`, aunque actualices los agentes desde la plataforma: un programa instalado anterior no arranca con ese ajuste. Consulta [Leer equipos Modbus y OPC UA](./edge-services.md#read-equipment).

## zh-CN

- 预览：边缘代理可以读取站点自有网络中的 Modbus TCP 设备和 OPC UA 服务器，并将读数存储为代理后方设备的测量值。它只读取，从不向设备写入。该功能默认关闭。站点自己的配置文件（`industrialReads`）列出允许使用的确切地址、寄存器或节点，以及设备，平台下发说明要读取什么的计划；超出该清单的计划会被拒绝。OPC UA 连接始终经过签名和加密，并且只接受站点已保存的服务器证书。在代理的存储目录中创建名为 `industrial-reads.stop` 的文件，即可停止所有读取。即使您从平台升级代理，也请先替换已安装的代理程序或镜像，再添加 `industrialReads`：旧版的已安装程序带有该设置时无法启动。参见[读取 Modbus 和 OPC UA 设备](./edge-services.md#read-equipment)。
