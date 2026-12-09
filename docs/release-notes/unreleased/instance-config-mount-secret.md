---
section: whats-new
---

## en

- **A versioned mount for an externally supplied instance configuration Secret.** The chart has a new optional value, `instance.configMountSecret`, used only beside `instance.existingSecret`. It names a versioned copy of the `dci-<id>-config` Secret, `dci-<id>-config-mount-` followed by 16 hex characters, that the pods mount instead of the original. `dcctl` stages that copy when the documents you supply still carry a setting a restarting pod of an older release would refuse. The original Secret keeps its name, both entries and the original root key, and `dcctl` still reads it to find the instance. Left empty, nothing changes. Before it stages a copy, `dcctl` checks both entries of the Secret, `instance` and `instance-runtime`, with the services' own loader, checks that they differ only in the root key, and checks that `instance.existingSecretChecksum` is the digest of `instance-runtime`; it refuses a Secret that fails any of these.

## es

- **Un montaje versionado para un Secret de configuración de instancia suministrado externamente.** El chart tiene un nuevo valor opcional, `instance.configMountSecret`, que solo se usa junto a `instance.existingSecret`. Nombra una copia versionada del Secret `dci-<id>-config`, `dci-<id>-config-mount-` seguido de 16 caracteres hexadecimales, que los pods montan en lugar del original. `dcctl` prepara esa copia cuando los documentos que usted suministra todavía contienen un ajuste que rechazaría un pod de una versión anterior al reiniciarse. El Secret original conserva su nombre, ambas entradas y la clave raíz original, y `dcctl` lo sigue leyendo para encontrar la instancia. Si se deja vacío, nada cambia. Antes de preparar una copia, `dcctl` comprueba las dos entradas del Secret, `instance` e `instance-runtime`, con el propio cargador de los servicios, comprueba que solo difieren en la clave raíz y comprueba que `instance.existingSecretChecksum` es el resumen de `instance-runtime`; rechaza un Secret que no supere alguna de estas comprobaciones.

## zh-CN

- **为外部提供的实例配置 Secret 提供版本化挂载。** Chart 新增了一个可选值 `instance.configMountSecret`，仅与 `instance.existingSecret` 一起使用。它指定 `dci-<id>-config` Secret 的一个版本化副本，名称为 `dci-<id>-config-mount-` 加 16 个十六进制字符，Pod 挂载该副本而不是原始 Secret。当您提供的文档仍包含旧版本 Pod 重启时会拒绝的设置时，`dcctl` 会准备该副本。原始 Secret 保留其名称、两个条目和原始根密钥，`dcctl` 仍通过读取它来查找实例。留空则不做任何更改。在准备副本之前，`dcctl` 会使用服务自身的加载器检查该 Secret 的两个条目 `instance` 和 `instance-runtime`，检查二者仅在根密钥上不同，并检查 `instance.existingSecretChecksum` 是否为 `instance-runtime` 的摘要；任何一项检查不通过，都会拒绝该 Secret。
