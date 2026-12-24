---
section: before-upgrade
---

## en

- Helm rejects duplicate JSON members in the instance configuration Secret and its mounted copy. Remove duplicate members before upgrading while preserving the effective configuration. If you manage the Secret referenced by `instance.existingSecret`, set `instance.existingSecretChecksum` to the SHA-256 digest of the updated `instance-runtime` document. If you use `instance.configMountSecret`, create a new versioned copy containing both cleaned entries and point that value to the new copy. Keep the existing root key in the dedicated Secret and the `instance` entry, and omit it from `instance-runtime`.

## es

- Helm rechaza los miembros JSON duplicados en el Secret de configuración de la instancia y en su copia montada. Elimina los miembros duplicados antes de actualizar sin cambiar la configuración efectiva. Si administras el Secret referenciado por `instance.existingSecret`, establece `instance.existingSecretChecksum` con el hash SHA-256 del documento `instance-runtime` actualizado. Si usas `instance.configMountSecret`, crea una nueva copia versionada que contenga ambas entradas corregidas y configura ese valor para que apunte a la nueva copia. Conserva la clave raíz existente en el Secret dedicado y en la entrada `instance`, y omítela de `instance-runtime`.

## zh-CN

- Helm 会拒绝实例配置 Secret 及其挂载副本中的重复 JSON 成员。请在升级前删除重复成员，保留当前生效的配置。如果你自行管理 `instance.existingSecret` 引用的 Secret，请计算更新后的 `instance-runtime` 文档的 SHA-256 摘要，并将其设为 `instance.existingSecretChecksum`。如果使用 `instance.configMountSecret`，请创建一个包含两个已清理条目的新版本副本，并将该值指向新副本。将现有根密钥保留在专用 Secret 和 `instance` 条目中，并从 `instance-runtime` 中移除。
