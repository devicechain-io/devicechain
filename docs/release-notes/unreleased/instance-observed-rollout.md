---
section: whats-new
---

## en

- **Instance rollout status.** Use `kubectl get dci` to see whether workloads are progressing. Missing enabled Deployments block readiness and upgrade completion. Upgrade results follow the revisions that change, including a new target that supersedes an active upgrade. Pinned areas can keep their versions and a new revision can retry a failed target. Availability drops after a completed rollout appear as degradation. A literal `mixed` image request matches only workloads all running that tag. Condition messages use generic wording for tags outside the release catalogue. Structured status still shows the observed tags.

## es

- **Estado del despliegue de la instancia.** Usa `kubectl get dci` para ver si el despliegue está avanzando. Si falta un Deployment habilitado, la instancia no queda lista y la actualización no se completa. El resultado sigue las revisiones que cambian, incluso cuando un nuevo destino sustituye a una actualización en curso. Las áreas fijadas pueden conservar su versión y una nueva revisión puede reintentar un destino fallido. Una pérdida de disponibilidad tras el despliegue se refleja como degradación. Una solicitud literal de la etiqueta `mixed` solo coincide si todas las cargas ejecutan esa etiqueta. Los mensajes de condición usan texto genérico para las etiquetas ajenas al catálogo de versiones. El estado estructurado sigue mostrando las etiquetas observadas.

## zh-CN

- **实例滚动更新状态。** 使用 `kubectl get dci` 查看工作负载的更新进度。缺少已启用功能域的 Deployment 会阻止实例就绪和升级完成。升级结果跟踪发生变化的修订版本，包括新目标取代正在进行的升级。固定版本的功能域可保留其版本，新的修订版本可以重试失败的目标版本。滚动更新完成后可用性下降会显示为降级。请求字面镜像标签 `mixed` 时，只有所有工作负载都运行该标签才算匹配。对于发布目录之外的标签，条件消息使用通用措辞，结构化状态仍会显示实际观测到的标签。
