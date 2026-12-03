---
section: whats-new
---

## en

- Attribute equality lookups use a digest index with an exact value comparison. The old raw-value index, which refuses incompressible values over about 2.7 KB, is kept this release for rolling upgrades. It will be removed in a later minor release, which lifts that refusal.

## es

- Las búsquedas de atributos por igualdad usan un índice de resúmenes con una comparación exacta del valor. El índice anterior de valores sin resumir, que rechaza valores incompresibles de más de unos 2,7 KB, se conserva en esta versión para las actualizaciones graduales. Se eliminará en una versión menor posterior, lo que suprime ese rechazo.

## zh-CN

- 属性相等查询使用摘要索引，并对原始值进行精确比较。旧的原始值索引会拒绝超过约 2.7 KB 的不可压缩值；本次发布保留该索引以支持滚动升级。后续次要版本将移除旧索引，届时将解除这一限制。
