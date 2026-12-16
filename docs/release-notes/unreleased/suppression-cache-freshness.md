---
section: whats-new
---

## en

- **Maintenance windows take effect more reliably.** A replica now applies a window it creates
  to the next matching alarm, even if another evaluation was in progress. A replica with cached
  windows detects replacements on the next alarm. If it last found no windows for a tenant, it
  checks again only every five seconds, so a window created on another replica can take up to
  five seconds to take effect there. Replicas running the previous version keep the previous
  behavior until upgraded.

## es

- **Las ventanas de mantenimiento se aplican de forma más fiable.** Ahora, la réplica que crea
  una ventana la aplica a la siguiente alarma que cumpla sus condiciones, aunque ya estuviera
  evaluando otra alarma. Una réplica con ventanas en caché detecta las sustituciones al evaluar
  la siguiente alarma. Si en la última consulta no encontró ventanas para un inquilino, solo
  vuelve a consultar cada cinco segundos. Por eso, una ventana creada en otra réplica puede
  tardar hasta cinco segundos en surtir efecto en la primera. Las réplicas que aún ejecutan
  la versión anterior mantienen el comportamiento previo hasta que se actualicen.

## zh-CN

- **维护窗口的应用更加可靠。** 即使创建窗口时正在评估另一条告警，创建该窗口的副本现在也会将其
  应用于下一条符合条件的告警。已缓存窗口的副本会在评估下一条告警时检测到窗口替换。如果副本上次
  查询时发现某个租户没有窗口，就只会每五秒重新查询一次。因此，在其他副本上创建的窗口最多可能
  需要五秒才能在该副本上生效。仍在运行旧版本的副本在升级前会保持原有行为。
