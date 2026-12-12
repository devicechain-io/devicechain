---
section: before-upgrade
---

## en

- **`helm upgrade` refuses an `instance.configMountSecret` that names a missing Secret.** When the chart can read the instance config Secret from the cluster but the copy named by `instance.configMountSecret` does not exist, the upgrade now stops with a message naming the copy, instead of rolling out pods that wait on a Secret that is not there. An offline render (`helm template`) is unchanged. Before you upgrade, either create the copy from `dci-<id>-config` or remove the value. The root-key check on a runtime config now also recognizes key names written with Unicode characters that fold to the same letters.

## es

- **`helm upgrade` rechaza un `instance.configMountSecret` que nombra un Secret inexistente.** Cuando el chart puede leer del clúster el Secret de configuración de la instancia pero la copia nombrada por `instance.configMountSecret` no existe, la actualización ahora se detiene con un mensaje que nombra la copia, en lugar de desplegar pods que esperan un Secret que no está. Un renderizado sin conexión (`helm template`) no cambia. Antes de actualizar, cree la copia a partir de `dci-<id>-config` o elimine el valor. La comprobación de la clave raíz en una configuración de ejecución ahora también reconoce nombres de clave escritos con caracteres Unicode que equivalen a las mismas letras.

## zh-CN

- **当 `instance.configMountSecret` 指向不存在的 Secret 时，`helm upgrade` 会拒绝。** 当 chart 能从集群读取实例配置 Secret，但 `instance.configMountSecret` 指向的副本不存在时，升级现在会停止并给出指明该副本的消息，而不再部署等待一个并不存在的 Secret 的 Pod。离线渲染（`helm template`）不受影响。升级前，请基于 `dci-<id>-config` 创建该副本，或删除该值。运行时配置的根密钥检查现在也能识别用大小写折叠后等同于相同字母的 Unicode 字符书写的键名。
