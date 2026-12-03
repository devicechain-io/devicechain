---
section: whats-new
---

## en

- **Instance rollout status.** Use `kubectl get dci` to see whether workloads are progressing. Missing enabled Deployments block readiness and upgrade completion. Upgrade results follow the revisions that change, so pinned areas can keep their versions and a new revision can retry a failed target. Availability drops after a completed rollout appear as degradation.

## es

- **Estado del despliegue de la instancia.** Usa `kubectl get dci` para ver si el despliegue está avanzando. Si falta un Deployment habilitado, la instancia no queda lista y la actualización no se completa. El resultado sigue las revisiones que cambian. Las áreas fijadas pueden conservar su versión y una nueva revisión puede reintentar un destino fallido. Una pérdida de disponibilidad tras el despliegue se refleja como degradación.

## zh-CN

- **实例滚动更新状态。** 使用 `kubectl get dci` 查看工作负载的更新进度。缺少已启用功能域的 Deployment 会阻止实例就绪和升级完成。升级结果取决于发生变化的修订版本，固定版本的功能域可保留其版本，新的修订版本可以重试失败的目标版本。滚动更新完成后可用性下降会显示为降级。
