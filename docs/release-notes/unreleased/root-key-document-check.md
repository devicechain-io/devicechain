---
section: before-upgrade
order: 59
---

## en

- **Remove duplicate JSON members from an instance configuration Secret that you manage.** Helm now rejects them in the Secret and in its mounted copy. Remove the duplicates before upgrading and keep the effective configuration. With `instance.existingSecret`, set `instance.existingSecretChecksum` to the SHA-256 digest of the updated `instance-runtime` document. With `instance.configMountSecret`, create a new versioned copy that contains both cleaned entries and point that value to it. Keep the existing root key in the dedicated Secret and the `instance` entry, and omit it from `instance-runtime`.

## es

- **Elimina los miembros JSON duplicados del Secret de configuración de la instancia que administres.** Helm ahora los rechaza en el Secret y en su copia montada. Elimina los duplicados antes de actualizar sin cambiar la configuración efectiva. Con `instance.existingSecret`, establece `instance.existingSecretChecksum` con el hash SHA-256 del documento `instance-runtime` actualizado. Con `instance.configMountSecret`, crea una nueva copia versionada que contenga ambas entradas corregidas y apunta ese valor a ella. Conserva la clave raíz existente en el Secret dedicado y en la entrada `instance`, y omítela de `instance-runtime`.

## zh-CN

- **从你自行管理的实例配置 Secret 中移除重复的 JSON 成员。** Helm 现在会拒绝该 Secret 及其挂载副本中的重复成员。请在升级前删除重复项，并保留当前生效的配置。使用 `instance.existingSecret` 时，请将 `instance.existingSecretChecksum` 设为更新后的 `instance-runtime` 文档的 SHA-256 摘要。使用 `instance.configMountSecret` 时，请创建一个包含两个已清理条目的新版本副本，并将该值指向它。将现有根密钥保留在专用 Secret 和 `instance` 条目中，并从 `instance-runtime` 中移除。
