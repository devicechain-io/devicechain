---
section: whats-new
---

## en

- **Filter the Devices list by status.** A new Status filter on the Devices page keeps only online, offline or disconnected devices, with correct pages and totals across the whole fleet. The Online and Offline totals on Home now open the list already filtered. Status reads the live state, so it replaces the other list filters rather than combining with them. Set the optional `DeviceStateSearchCriteria.presenceSource` field to `ASSERTED` or `INFERRED` in a `deviceStates` search to distinguish a reported disconnect from silence. Filtering by Disconnected becomes available once device-state has finished upgrading.

## es

- **Filtra la lista de dispositivos por estado.** Un nuevo filtro de estado en la página de dispositivos muestra solo los dispositivos en línea, fuera de línea o desconectados, con páginas y totales correctos en toda la flota. Los totales En línea y Fuera de línea del inicio ahora abren la lista ya filtrada. El estado se lee del estado en vivo, por lo que reemplaza a los demás filtros de la lista en lugar de combinarse con ellos. En una búsqueda `deviceStates`, indica `ASSERTED` o `INFERRED` en el campo opcional `DeviceStateSearchCriteria.presenceSource` para distinguir una desconexión notificada del silencio. El filtro Desconectado estará disponible cuando device-state termine de actualizarse.

## zh-CN

- **按状态筛选设备列表。** 设备页面新增“状态”筛选，只显示在线、离线或已断开的设备，并在整个设备群范围内给出正确的分页和总数。主页上的“在线”和“离线”总数现在会打开已应用筛选的列表。状态读取自实时状态，因此会替换其他列表筛选条件，而不是与它们组合。在 `deviceStates` 搜索中，将可选字段 `DeviceStateSearchCriteria.presenceSource` 设为 `ASSERTED` 或 `INFERRED`，即可区分已上报的断开与单纯的静默。device-state 完成升级后即可按“已断开”筛选。
