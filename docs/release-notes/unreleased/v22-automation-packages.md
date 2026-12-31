---
section: whats-new
---

## en

- **Automation packages (Preview).** `exportAutomationPackage` writes alarm rules of a published device profile to a file, `planAutomationPackage` shows what that file would add to another profile, with tested results for each alarm that nothing blocks, and `applyAutomationPackageRule` adds one reviewed rule to that profile's draft. The profile must require approval, and approving and publishing the draft stay separate steps. Off by default: after every pod runs this release, set `automationPackagesPreview.enabled` to `true`.
- **Export and import alarm rules in the Console (Preview).** Where automation packages are turned on, a published profile version offers **Export alarm rules**, and **Set up a solution** offers **Import from a file**: match the readings, see what every rule would do here beside the rules you have, and add one rule at a time to the draft. See [Import alarm rules from a file](../user-guide/setting-up-a-solution.md#import).

## es

- **Paquetes de automatización (vista previa).** `exportAutomationPackage` escribe en un archivo las reglas de alarma de un perfil de dispositivo publicado, `planAutomationPackage` muestra qué añadiría ese archivo a otro perfil, con resultados probados para cada alarma que nada bloquee, y `applyAutomationPackageRule` añade una regla revisada al borrador de ese perfil. El perfil debe exigir aprobación, y aprobar y publicar el borrador siguen siendo pasos separados. Desactivado de forma predeterminada: cuando todos los pods ejecuten esta versión, establece `automationPackagesPreview.enabled` en `true`.
- **Exportar e importar reglas de alarma en la consola (vista previa).** Donde los paquetes de automatización están activados, cada versión publicada de un perfil ofrece **Exportar reglas de alarma** y **Configurar una solución** ofrece **Importar desde un archivo**: haz corresponder las lecturas, mira qué haría cada regla aquí junto a las reglas que ya tienes y añade al borrador una regla cada vez. Consulta [Importa reglas de alarma desde un archivo](../user-guide/setting-up-a-solution.md#import).

## zh-CN

- **自动化包（预览）。** `exportAutomationPackage` 将已发布设备配置文件中的告警规则写入一个文件；`planAutomationPackage` 显示该文件会为另一个配置文件添加什么，并给出每条未被阻止的告警的测试结果；`applyAutomationPackageRule` 将一条经过审核的规则添加到该配置文件的草稿。该配置文件必须要求审批，草稿的批准和发布仍是独立的步骤。默认关闭：待所有 Pod 都运行本版本后，将 `automationPackagesPreview.enabled` 设为 `true`。
- **在控制台中导出和导入告警规则（预览）。** 启用自动化包后，设备配置文件的每个已发布版本都提供**导出告警规则**，**设置解决方案**则提供**从文件导入**：对应读数，将每条规则在此处的作用与已有规则并列查看，然后逐条添加到草稿。请参阅[从文件导入告警规则](../user-guide/setting-up-a-solution.md#import)。
