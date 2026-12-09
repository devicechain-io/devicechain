---
section: before-upgrade
---

## en

- **Two environment variable names are now set only by the chart.** A functional area's `extraEnv` may no longer set `DC_POD_UID`, in any area, or `DC_REPLAY_WRITER_ROLLOUT`, in `event-management`. The chart sets both itself, from the pod's own UID and from the Deployment's update strategy, and a later entry with the same name would replace them. A release that sets either one fails to render and names the entry: remove it before upgrading. No earlier release read `DC_POD_UID`, so `dcctl upgrade` drops an entry with that name from the `lwm2m-ingest` and `sparkplug-ingest` values it carries forward, and prints the entry it dropped. An `extraSecrets` entry named like a versioned mount copy (`dci-<id>-config-mount-` followed by 16 hex characters) is still accepted, unless the Secret by that name is a copy `dcctl` staged or the one `instance.configMountSecret` selects.

## es

- **Dos nombres de variables de entorno los establece ahora solo el chart.** El `extraEnv` de un área funcional ya no puede establecer `DC_POD_UID`, en ninguna área, ni `DC_REPLAY_WRITER_ROLLOUT`, en `event-management`. El chart establece ambas por sí mismo, a partir del UID del propio pod y de la estrategia de actualización del Deployment, y una entrada posterior con el mismo nombre las sustituiría. Una versión que establezca cualquiera de las dos no se renderiza y nombra la entrada: elimínela antes de actualizar. Ninguna versión anterior leía `DC_POD_UID`, así que `dcctl upgrade` descarta una entrada con ese nombre de los valores de `lwm2m-ingest` y `sparkplug-ingest` que traslada, e imprime la entrada que descartó. Una entrada de `extraSecrets` con un nombre como el de una copia de montaje versionada (`dci-<id>-config-mount-` seguido de 16 caracteres hexadecimales) se sigue aceptando, salvo que el Secret con ese nombre sea una copia que preparó `dcctl` o la que selecciona `instance.configMountSecret`.

## zh-CN

- **现在有两个环境变量名称只由 Chart 设置。** 功能区的 `extraEnv` 不能再设置 `DC_POD_UID`（任何功能区）或 `DC_REPLAY_WRITER_ROLLOUT`（`event-management`）。Chart 会自行设置这两个变量，分别取自 Pod 自身的 UID 和 Deployment 的更新策略，而同名的后续条目会替换它们。设置了其中任何一个的版本将无法渲染，并会指出该条目：请在升级前删除它。此前没有任何版本读取 `DC_POD_UID`，因此 `dcctl upgrade` 会从其沿用的 `lwm2m-ingest` 和 `sparkplug-ingest` 值中丢弃该名称的条目，并打印被丢弃的条目。名称形如版本化挂载副本（`dci-<id>-config-mount-` 加 16 个十六进制字符）的 `extraSecrets` 条目仍然被接受，除非该名称的 Secret 是 `dcctl` 准备的副本，或是 `instance.configMountSecret` 所选的副本。
