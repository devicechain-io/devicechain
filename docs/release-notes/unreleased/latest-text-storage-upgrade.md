---
section: before-upgrade
---

## en

- **Latest STRING readings during rolling upgrades.** Old and new device-state pods can overlap safely: new pods keep writing text longer than 256 bytes inline, exactly where old pods read it, and also store a separate digest-linked copy. Every pod of either version returns the full text throughout the rollout. No backfill is required.

## es

- **Lecturas STRING actuales durante las actualizaciones graduales.** Los pods antiguos y nuevos de device-state pueden convivir sin problemas: los pods nuevos siguen escribiendo en la fila principal los textos de más de 256 bytes, justo donde los leen los pods antiguos, y además guardan una copia aparte vinculada por resumen. Todos los pods, de cualquier versión, devuelven el texto completo durante todo el despliegue. No es necesario rellenar datos históricos.

## zh-CN

- **滚动升级期间的最新 STRING 读数。** 新旧 device-state pod 可以安全并存：新 pod 仍将超过 256 字节的文本写入主行（即旧 pod 读取的位置），同时另存一份通过摘要关联的副本。整个升级过程中，任一版本的 pod 都返回完整文本。无需回填历史数据。
