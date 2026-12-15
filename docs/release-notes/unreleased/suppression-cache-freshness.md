---
section: whats-new
---

## en

- **Maintenance windows take effect without a cached gap.** A window created on a replica now
  suppresses that replica's next alarm even when an alarm was being evaluated at the moment it was
  created, and replacing one window with another is noticed by every replica at its next alarm
  rather than up to five seconds later.

## es

- **Las ventanas de mantenimiento entran en vigor sin un hueco de caché.** Una ventana creada en
  una réplica suprime ahora la siguiente alarma de esa réplica incluso cuando se estaba evaluando
  una alarma en el momento de crearla, y la sustitución de una ventana por otra la detecta cada
  réplica en su siguiente alarma en lugar de hasta cinco segundos después.

## zh-CN

- **维护窗口生效时不再有缓存空档。** 现在，在某个副本上创建的窗口会抑制该副本的下一条告警，即使创建
  时正有告警在评估中；用一个窗口替换另一个窗口时，每个副本都会在其下一条告警时察觉，而不是最多五秒
  之后。
