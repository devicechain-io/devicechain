---
section: whats-new
order: 121
---

## en

- **Publishing usage for a provider (Preview).** An instance can publish its sealed daily usage per tenant so that a provider can collect it with read-only Kubernetes access. It is off by default. Set `usageReports.enabled: true` in your values file, apply it with `dcctl upgrade --values`, and bind the new reader Role to the provider's identity. See [Letting a provider collect usage](./running-as-a-service.md#publishing-usage).

## es

- **Publicar el uso para un proveedor (vista previa).** Una instancia puede publicar su uso diario cerrado por inquilino para que un proveedor lo recopile con acceso de solo lectura a Kubernetes. Está desactivado por defecto. Pon `usageReports.enabled: true` en tu archivo de valores, aplícalo con `dcctl upgrade --values` y vincula el nuevo Role de lectura a la identidad del proveedor. Consulta [Permitir que un proveedor recopile el uso](./running-as-a-service.md#publishing-usage).

## zh-CN

- **为提供方发布用量（预览）。** 实例可以发布每个租户已封存的每日用量，供提供方通过 Kubernetes 只读访问权限采集。该功能默认关闭。请在 values 文件中设置 `usageReports.enabled: true`，使用 `dcctl upgrade --values` 应用，并将新的只读 Role 绑定到提供方的身份。参见[让提供方采集用量](./running-as-a-service.md#publishing-usage)。
