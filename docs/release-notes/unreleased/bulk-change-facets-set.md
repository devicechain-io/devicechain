---
section: whats-new
---

## en

- **Bulk changes can set a device facet.** Use `facets.set` to set one declared shared facet on an explicit list of devices. An identical value is skipped. A committed write records `SERVER_APPLIED` immediately. The bulk change requires writer enforcement and a verified zero orphan count. During a rolling upgrade, use upgraded endpoints to inspect facet progress.

## es

- **Los cambios masivos pueden establecer una faceta de dispositivo.** Usa `facets.set` para establecer una faceta compartida declarada en una lista explícita de dispositivos. Si el valor es idéntico, se omite. Cada escritura confirmada por el servidor registra `SERVER_APPLIED` de inmediato. El cambio masivo requiere la aplicación del protocolo de escritura y la verificación de que no quedan filas huérfanas. Durante una actualización gradual, consulta el progreso de las facetas en los puntos de conexión actualizados.

## zh-CN

- **批量变更可以设置设备分面。** 使用 `facets.set` 为明确指定的设备列表设置一个已声明的共享分面。现有值相同时会跳过。服务器提交写入后会立即记录 `SERVER_APPLIED`。此批量变更要求强制执行写入协议，并确认孤立记录数为零。在滚动升级期间，请通过已升级的端点查看分面变更的进度。
