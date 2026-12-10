---
section: before-upgrade
---

## en

- **Before upgrading an instance that uses `instance.existingSecret`.** `dcctl` checks the external `dci-<id>-config` Secret before it stages a versioned mount copy, and refuses a Secret that fails any check. Both entries, `instance` and `instance-runtime`, must load with the services' own loader; the two must differ only in the root key; and `instance.existingSecretChecksum` must be the digest of `instance-runtime`. Fix the Secret, or the checksum value, before you run the upgrade. When the documents you supply still carry a setting that a restarting pod of an older release would refuse, `dcctl` stages the copy and sets `instance.configMountSecret` for you, so pods of both releases can mount a configuration they accept while the rollout runs; the original Secret is left unchanged.

## es

- **Antes de actualizar una instancia que usa `instance.existingSecret`.** `dcctl` comprueba el Secret externo `dci-<id>-config` antes de preparar una copia de montaje versionada, y rechaza un Secret que no supere alguna comprobación. Las dos entradas, `instance` e `instance-runtime`, deben cargarse con el propio cargador de los servicios; deben diferir solo en la clave raíz; y `instance.existingSecretChecksum` debe ser el resumen de `instance-runtime`. Corrija el Secret, o el valor del resumen, antes de ejecutar la actualización. Cuando los documentos que usted suministra todavía contienen un ajuste que rechazaría un pod de una versión anterior al reiniciarse, `dcctl` prepara la copia y establece `instance.configMountSecret` por usted, de modo que los pods de ambas versiones puedan montar una configuración que aceptan mientras se ejecuta el despliegue; el Secret original no se modifica.

## zh-CN

- **升级使用 `instance.existingSecret` 的实例之前。** 在准备版本化挂载副本之前，`dcctl` 会检查外部的 `dci-<id>-config` Secret，任何一项检查不通过都会拒绝该 Secret。两个条目 `instance` 和 `instance-runtime` 必须能被服务自身的加载器加载；二者只能在根密钥上不同；`instance.existingSecretChecksum` 必须是 `instance-runtime` 的摘要。请在执行升级之前修正该 Secret 或摘要值。当您提供的文档仍包含旧版本 Pod 重启时会拒绝的设置时，`dcctl` 会为您准备副本并设置 `instance.configMountSecret`，使两个版本的 Pod 在滚动升级期间都能挂载各自接受的配置；原始 Secret 保持不变。
