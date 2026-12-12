---
section: before-upgrade
---

## en

- **The `instance.configMountSecret` copy is checked like the instance config Secret.** When `instance.configMountSecret` names a copy of the instance config Secret, `helm upgrade` now refuses the copy unless its `instance-runtime` entry omits the root key and its `instance` entry holds the deployed root key, which are the checks the canonical Secret already gets. Before you upgrade, make sure the copy holds the same two entries as the Secret named by `instance.existingSecret`.

## es

- **La copia de `instance.configMountSecret` se comprueba igual que el Secret de configuración de la instancia.** Cuando `instance.configMountSecret` nombra una copia del Secret de configuración de la instancia, `helm upgrade` ahora rechaza la copia salvo que su entrada `instance-runtime` omita la clave raíz y su entrada `instance` contenga la clave raíz desplegada, que son las comprobaciones que ya recibe el Secret canónico. Antes de actualizar, asegúrese de que la copia contiene las mismas dos entradas que el Secret indicado en `instance.existingSecret`.

## zh-CN

- **`instance.configMountSecret` 副本的检查与实例配置 Secret 相同。** 当 `instance.configMountSecret` 指向实例配置 Secret 的副本时，`helm upgrade` 现在会拒绝该副本，除非其 `instance-runtime` 条目不包含根密钥，且其 `instance` 条目包含已部署的根密钥。规范 Secret 本来就要接受这两项检查。升级前，请确认该副本与 `instance.existingSecret` 指定的 Secret 含有相同的两个条目。
