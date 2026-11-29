---
section: whats-new
---

## en

- **A late breaching reading older than a clear no longer hides later breaches.** When a
  threshold alarm cleared on a reading and an older breaching reading of the same device arrived
  afterwards, inside the lateness budget, the rule counted itself raised again while the alarm
  stayed cleared, because the older raise came before the clear. Every later breach was then
  absorbed until the device recovered. That older reading is now refused and counted as a late
  sample, as it already was while the alarm was raised, so the next breach raises the alarm.

## es

- **Una lectura atrasada que incumple el umbral y es anterior a una resolución ya no oculta los
  incumplimientos posteriores.** Cuando una alarma de umbral se resolvía con una lectura y después
  llegaba, dentro del margen de retraso, una lectura anterior del mismo dispositivo que incumplía
  el umbral, la regla volvía a contarse como levantada mientras la alarma seguía resuelta, porque
  esa activación era anterior a la resolución. Todos los incumplimientos posteriores quedaban
  absorbidos hasta que el dispositivo se recuperaba. Ahora esa lectura anterior se rechaza y se
  cuenta como muestra atrasada, como ya ocurría con la alarma levantada, así que el siguiente
  incumplimiento levanta la alarma.

## zh-CN

- **晚到且早于恢复时间的越限读数不再掩盖之后的越限。** 当阈值告警因某条读数恢复后，同一设备一条更早的越限读数在延迟预算内才到达时，规则会重新认为自己处于触发状态，而告警仍保持已清除，因为这次触发早于恢复。此后的所有越限都会被吞掉，直到设备恢复正常。现在这条更早的读数会被拒绝并计为迟到样本（告警处于触发状态时本来就是如此），因此下一次越限会触发告警。
