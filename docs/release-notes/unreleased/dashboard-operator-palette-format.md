---
section: before-upgrade
---

## en

- **A dashboard set to the operator palette is saved in a newer definition format.** A board whose palette is **Operator** is stored with `schemaVersion` 4; every other board stays at 3. Software from before this release refuses a version-4 board with "saved by a newer version" instead of opening it: a console tab or `/dash` page that was loaded before the upgrade and not reloaded since, and an application embedding an earlier `@devicechain/dashboards`. That is deliberate, because an earlier editor would otherwise open the board, drop the palette and save the loss. Reload console and `/dash` tabs after the upgrade, and update the dashboard packages in an embedding application before setting a board it shows to **Operator**. Setting the palette back to **Standard** stores the board at version 3 again. The `?palette=operator` parameter and the `palette` prop change nothing that is stored.

## es

- **Un panel con la paleta de operador se guarda en un formato de definición más reciente.** Un panel cuya paleta es **Operador** se almacena con `schemaVersion` 4; todos los demás siguen en 3. El software anterior a esta versión rechaza un panel de versión 4 con el mensaje «guardado con una versión más reciente» en lugar de abrirlo: una pestaña de la consola o una página de `/dash` cargada antes de la actualización y no recargada desde entonces, y una aplicación que embebe un `@devicechain/dashboards` anterior. Es deliberado, porque de otro modo un editor anterior abriría el panel, descartaría la paleta y guardaría la pérdida. Recarga las pestañas de la consola y de `/dash` después de la actualización, y actualiza los paquetes de paneles de una aplicación que los embebe antes de poner en **Operador** un panel que muestre. Al volver a poner la paleta en **Estándar**, el panel se almacena de nuevo con la versión 3. El parámetro `?palette=operator` y la propiedad `palette` no cambian nada de lo almacenado.

## zh-CN

- **使用操作员配色的仪表板以更新的定义格式保存。** 配色为**操作员**的仪表板以 `schemaVersion` 4 存储；其他仪表板仍为 3。早于本版本的软件会以“由更新版本保存”为由拒绝打开版本 4 的仪表板：升级前加载且此后未重新加载的控制台标签页或 `/dash` 页面，以及嵌入了较早版本 `@devicechain/dashboards` 的应用。这是有意为之，否则较早的编辑器会打开该仪表板、丢弃配色并把这一丢失保存下来。升级后请重新加载控制台和 `/dash` 标签页；对于嵌入仪表板的应用，请先更新其仪表板软件包，再把它显示的仪表板设为**操作员**。把配色改回**标准**后，仪表板会再次以版本 3 存储。`?palette=operator` 参数和 `palette` 属性不会改变任何已存储的内容。
