---
section: whats-new
---

## en

- **A chart value for a versioned mount of an externally supplied instance configuration Secret.** The chart has a new optional value, `instance.configMountSecret`, used only beside `instance.existingSecret`. It names a versioned copy of the `dci-<id>-config` Secret, `dci-<id>-config-mount-` followed by 16 lowercase hex characters, that the pods mount instead of the original. You create the copy and set the value yourself; `dcctl upgrade` does not stage it in this release. The original Secret keeps its name, both entries and the original root key, and `dcctl` still reads it to find the instance. Left empty, nothing changes.

## es

- **Un valor del chart para un montaje versionado de un Secret de configuración de instancia suministrado externamente.** El chart tiene un nuevo valor opcional, `instance.configMountSecret`, que solo se usa junto a `instance.existingSecret`. Nombra una copia versionada del Secret `dci-<id>-config`, `dci-<id>-config-mount-` seguido de 16 caracteres hexadecimales en minúsculas, que los pods montan en lugar del original. Usted crea la copia y establece el valor; `dcctl upgrade` no la prepara en esta versión. El Secret original conserva su nombre, ambas entradas y la clave raíz original, y `dcctl` lo sigue leyendo para encontrar la instancia. Si se deja vacío, nada cambia.

## zh-CN

- **用于外部提供的实例配置 Secret 的版本化挂载的 Chart 值。** Chart 新增了一个可选值 `instance.configMountSecret`，仅与 `instance.existingSecret` 一起使用。它指定 `dci-<id>-config` Secret 的一个版本化副本，名称为 `dci-<id>-config-mount-` 加 16 个小写十六进制字符，Pod 挂载该副本而不是原始 Secret。副本需要您自行创建并设置该值；本版本中 `dcctl upgrade` 不会准备它。原始 Secret 保留其名称、两个条目和原始根密钥，`dcctl` 仍通过读取它来查找实例。留空则不做任何更改。
