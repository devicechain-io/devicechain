---
section: before-upgrade
---

## en

- **An instance that uses `instance.existingSecret`: `dcctl upgrade` does not check or stage the configuration Secret for you.** This release adds the optional chart value `instance.configMountSecret` (see below), but `dcctl upgrade` neither validates the external `dci-<id>-config` Secret nor creates a versioned mount copy of it, and it never sets that value. Keep the Secret current as before: it needs the `instance` and `instance-runtime` entries, and `instance.existingSecretChecksum` must be the sha256 of `instance-runtime`, as 64 lowercase hex characters. Leave `instance.configMountSecret` empty unless you have created a copy yourself.

## es

- **Una instancia que usa `instance.existingSecret`: `dcctl upgrade` no comprueba ni prepara por usted el Secret de configuración.** Esta versión añade el valor opcional del chart `instance.configMountSecret` (véase más abajo), pero `dcctl upgrade` no valida el Secret externo `dci-<id>-config` ni crea una copia de montaje versionada de él, y nunca establece ese valor. Mantenga el Secret al día como hasta ahora: necesita las entradas `instance` e `instance-runtime`, y `instance.existingSecretChecksum` debe ser el sha256 de `instance-runtime`, con 64 caracteres hexadecimales en minúsculas. Deje `instance.configMountSecret` vacío salvo que haya creado usted mismo una copia.

## zh-CN

- **使用 `instance.existingSecret` 的实例：`dcctl upgrade` 不会替您检查或准备配置 Secret。** 本版本新增可选的 Chart 值 `instance.configMountSecret`（见下文），但 `dcctl upgrade` 既不会校验外部的 `dci-<id>-config` Secret，也不会为其创建版本化挂载副本，更不会设置该值。请像以前一样保持该 Secret 为最新：它需要 `instance` 和 `instance-runtime` 两个条目，且 `instance.existingSecretChecksum` 必须是 `instance-runtime` 的 sha256，即 64 个小写十六进制字符。除非您已自行创建了副本，否则请让 `instance.configMountSecret` 保持为空。
