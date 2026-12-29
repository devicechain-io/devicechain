---
section: whats-new
---

## en

- **Automation packages (Preview).** `exportAutomationPackage` writes alarm rules of a published device profile to a file, `planAutomationPackage` shows what that file would add to another profile, with tested results for each alarm, and `applyAutomationPackageRule` adds one reviewed rule to that profile's draft. The profile must require approval, and approving and publishing the draft stay separate steps. Off by default: after every pod runs this release, set `automationPackagesPreview.enabled` to `true`.

## es

- **Paquetes de automatización (vista previa).** `exportAutomationPackage` escribe en un archivo las reglas de alarma de un perfil de dispositivo publicado, `planAutomationPackage` muestra qué añadiría ese archivo a otro perfil, con resultados probados para cada alarma, y `applyAutomationPackageRule` añade una regla revisada al borrador de ese perfil. El perfil debe exigir aprobación, y aprobar y publicar el borrador siguen siendo pasos separados. Desactivado de forma predeterminada: cuando todos los pods ejecuten esta versión, establece `automationPackagesPreview.enabled` en `true`.

## zh-CN

- **自动化包（预览）。** `exportAutomationPackage` 将已发布设备配置文件中的告警规则写入一个文件；`planAutomationPackage` 显示该文件会为另一个配置文件添加什么，并给出每条告警的测试结果；`applyAutomationPackageRule` 将一条经过审核的规则添加到该配置文件的草稿。该配置文件必须要求审批，草稿的批准和发布仍是独立的步骤。默认关闭：待所有 Pod 都运行本版本后，将 `automationPackagesPreview.enabled` 设为 `true`。
