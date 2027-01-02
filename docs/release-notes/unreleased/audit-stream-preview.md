---
section: before-upgrade
---

## en

- **Audit stream Preview.** Leave `auditStreamPreview.enabled` off during the upgrade to v2.4. Once every pod runs v2.4 or later, you can set it to `true` in a separate upgrade to prepare the instance delivery tables. A current superuser can configure and test the receiver in `/admin/graphql`. Capture starts only on request. Save each new signing key when it is returned. You cannot read it again.

## es

- **Vista previa del flujo de auditoría.** Mantén `auditStreamPreview.enabled` desactivado durante la actualización a v2.4. Cuando todos los pods ejecuten v2.4 o posterior, puedes establecerlo en `true` en otra actualización para preparar las tablas de entrega de la instancia. Un superusuario con permisos vigentes puede configurar y probar el receptor en `/admin/graphql`. La captura solo se inicia a petición. Guarda cada clave de firma nueva al recibirla. No podrás volver a consultarla.

## zh-CN

- **审计流预览。** 升级到 v2.4 期间，请保持 `auditStreamPreview.enabled` 关闭。所有 Pod 都运行 v2.4 或更高版本后，可在单独一次升级中将其设为 `true`，为实例创建投递表。当前具有超级用户权限的用户可通过 `/admin/graphql` 配置并测试接收端。采集需要手动启动。请在收到新签名密钥时将其保存，之后无法再次查看。
