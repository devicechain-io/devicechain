---
section: whats-new
---

## en

- **Rollout status.** The operator now rechecks `RolloutComplete` when only the image index digest in a Pod’s specification changes. An unreadable Node triggers a 30-second retry only when the operator needs its platform to verify the running image.

## es

- **Estado del despliegue.** El operador vuelve a evaluar `RolloutComplete` cuando solo cambia el resumen criptográfico del índice de imágenes en la especificación de un Pod. Si el operador no puede leer un Node, solo vuelve a intentarlo al cabo de 30 segundos si necesita conocer su plataforma para verificar la imagen en ejecución.

## zh-CN

- **滚动更新状态。** 即使只有 Pod 规约中的镜像索引摘要发生变化，Operator 也会重新评估 `RolloutComplete`。如果无法读取节点信息，Operator 仅在需要根据节点平台验证运行中的镜像时才会在 30 秒后重试。
