---
section: before-upgrade
order: 31
---

## en

- **Check every instance before installing v2.0.** If an instance still has Ingresses but no Gateway, `dcctl install` stops before updating the operator, the CRD or the install record. Follow the [Gateway cutover steps](./ingress-cutover.md) with v1.18 `dcctl`. When dropping legacy Ingresses, only the deployed chart’s HTTPRoutes need acceptance by the instance’s Gateway.
- After a chart download fails, `dcctl` stops before retrying the apply if the cluster identity changes or it cannot confirm that it still holds the cluster lease.

## es

- **Revisa todas las instancias antes de instalar v2.0.** Si una instancia aún tiene recursos Ingress pero no tiene Gateway, `dcctl install` se detiene antes de actualizar el operador, la CRD o el registro de instalación. Sigue los [pasos para migrar al Gateway](./ingress-cutover.md) con `dcctl` v1.18. Para retirar los Ingress anteriores, el Gateway de la instancia solo tiene que aceptar las HTTPRoute del chart desplegado.
- Si falla la descarga de un chart, `dcctl` se detiene antes de volver a aplicar los cambios si cambia la identidad del clúster o si no puede confirmar que aún posee el bloqueo del clúster.

## zh-CN

- **安装 v2.0 前请检查所有实例。** 如果某个实例仍有 Ingress 却没有 Gateway，`dcctl install` 会在更新算子、CRD 或安装记录之前停止。请使用 v1.18 的 `dcctl` 按照[切换到 Gateway 的步骤](./ingress-cutover.md)完成迁移。移除旧 Ingress 时，实例的 Gateway 只需接受已部署的 Chart 中的 HTTPRoute。
- Chart 下载失败后，如果集群身份发生变化或无法确认仍持有集群租约，`dcctl` 会在重试应用更改之前停止。
