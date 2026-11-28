---
section: before-upgrade
---

## en

- **Latest STRING readings during rolling upgrades.** While old and new device-state pods overlap, an old pod can return null for text longer than 256 bytes stored separately by a new pod. Completing the rollout to all device-state pods ends this window. Old pods keep writing text inline, which new readers prefer; the next accepted write from a new pod restores inline storage or a digest-linked sibling as appropriate. No backfill is required.

## es

- **Lecturas STRING actuales durante las actualizaciones graduales.** Mientras conviven pods antiguos y nuevos de device-state, un pod antiguo puede devolver null para textos de más de 256 bytes guardados por separado por un pod nuevo. Completar el despliegue en todos los pods de device-state termina este período. Los pods antiguos siguen escribiendo el texto en la fila principal y los lectores nuevos dan prioridad a ese valor; la siguiente escritura aceptada de un pod nuevo restablece el almacenamiento en línea o vinculado por resumen, según corresponda. No es necesario rellenar datos históricos.

## zh-CN

- **滚动升级期间的最新 STRING 读数。** 新旧 device-state pod 并存期间，旧 pod 可能对新 pod 单独存储的超过 256 字节的文本返回 null。完成所有 device-state pod 的升级后，此现象即结束。旧 pod 仍将文本写入主行，新读取端优先使用该值；新 pod 的下一次被接受的写入会根据文本长度恢复行内或摘要关联的存储形式。无需回填历史数据。
