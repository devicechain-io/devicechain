---
section: before-upgrade
order: 14
---

## en

- **Provider console permissions.** Nobody can change an instance from the console after this upgrade until you grant `management:authorize`, `operations:request` and `operations:approve`. A request to `POST /instances/{id}/operations` now needs `operations:request` instead of `adoption:plan`.

## es

- **Permisos de la consola del proveedor.** Tras esta actualización nadie puede cambiar una instancia desde la consola hasta que concedas `management:authorize`, `operations:request` y `operations:approve`. Una solicitud a `POST /instances/{id}/operations` requiere ahora `operations:request` en lugar de `adoption:plan`.

## zh-CN

- **提供方控制台权限。** 升级后，在你授予 `management:authorize`、`operations:request` 和 `operations:approve` 之前，任何人都无法从控制台更改实例。对 `POST /instances/{id}/operations` 的请求现在需要 `operations:request`，而不是 `adoption:plan`。
