---
section: whats-new
---

## en

- **The detection engine reports which tenants its retained last-clear times belong to.** The engine keeps the time of the last clear for every rule and device that has cleared, without expiry, and until now reported them only as one instance-wide total (`devicechain_eventprocessing_detect_fall_floors`), so a tenant whose alarms had all cleared held state that no per-tenant figure showed. The new gauge `devicechain_eventprocessing_detect_tenants_over_keyed_state_budget` counts the tenants whose live keys plus retained last-clear times exceed the per-tenant live-key threshold, and the `event-processing` log names each such tenant with both numbers. It reads zero until a tenant crosses the threshold and is never below `devicechain_eventprocessing_detect_tenants_over_live_key_budget`, whose meaning is unchanged. This is a report only: nothing is suppressed, no retained time is dropped, and no setting, alert rule or stored data changes.

## es

- **El motor de detección informa a qué inquilinos pertenecen las horas de última resolución que conserva.** El motor conserva, sin caducidad, la hora de la última resolución de cada regla y dispositivo que se resolvió, y hasta ahora solo las informaba como un total de toda la instancia (`devicechain_eventprocessing_detect_fall_floors`), de modo que un inquilino cuyas alarmas se habían resuelto todas conservaba un estado que ninguna cifra por inquilino mostraba. El nuevo indicador `devicechain_eventprocessing_detect_tenants_over_keyed_state_budget` cuenta los inquilinos cuyas claves vivas más las horas de última resolución conservadas superan el umbral de claves vivas por inquilino, y el registro de `event-processing` nombra a cada uno de ellos con ambas cifras. Vale cero hasta que un inquilino cruza el umbral y nunca es menor que `devicechain_eventprocessing_detect_tenants_over_live_key_budget`, cuyo significado no cambia. Es solo un informe: no se suprime nada, no se descarta ninguna hora conservada y no cambia ningún ajuste, regla de alerta ni dato almacenado.

## zh-CN

- **检测引擎现在会报告所保留的最近恢复时间属于哪些租户。** 引擎为每条曾经恢复过的规则与设备组合保留最近一次恢复的时间，且永不过期；此前这些时间只以一个实例总量报告（`devicechain_eventprocessing_detect_fall_floors`），因此告警已全部恢复的租户所持有的状态不会出现在任何逐租户数值中。新的指标 `devicechain_eventprocessing_detect_tenants_over_keyed_state_budget` 统计活动键加上所保留的最近恢复时间后超过逐租户活动键阈值的租户，`event-processing` 的日志会列出每个这样的租户及这两个数值。在有租户越过阈值之前它为零，并且不会低于 `devicechain_eventprocessing_detect_tenants_over_live_key_budget`，后者的含义不变。它仅作报告：不会抑制任何内容，不会丢弃任何保留的时间，也不会更改任何设置、告警规则或已存储的数据。
