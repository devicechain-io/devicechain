---
section: whats-new
---

## en

- **A threshold alarm left cleared by an earlier release raises again on its next breach after the
  upgrade.** A checkpoint written by v1.9 or v1.10 can hold a threshold rule as raised while its
  alarm is cleared: v1.9 stamped a breach at the same instant as the clear before it, and v1.9 and
  v1.10 counted a late breaching reading older than a clear as a new raise. The alarm kept the
  clear, but the rule counted itself raised, so it absorbed later breaches until the device
  recovered. When event-processing now starts from such a checkpoint, it treats that rule as
  cleared, so the next breaching reading raises the alarm. A raise that came after its clear is
  kept as it was. Nothing needs to be done.

## es

- **Una alarma de umbral que una versión anterior dejó resuelta vuelve a levantarse con el siguiente
  incumplimiento tras la actualización.** Un punto de control escrito por v1.9 o v1.10 puede guardar
  una regla de umbral como levantada mientras su alarma está resuelta: v1.9 marcaba un
  incumplimiento en el mismo instante que la resolución anterior, y v1.9 y v1.10 contaban una
  lectura atrasada que incumplía el umbral y era anterior a una resolución como una nueva
  activación. La alarma mantenía la resolución, pero la regla se contaba como levantada, así que
  absorbía los incumplimientos posteriores hasta que el dispositivo se recuperaba. Ahora, cuando
  event-processing arranca desde un punto de control así, trata esa regla como resuelta, de modo
  que la siguiente lectura que incumple el umbral levanta la alarma. Una activación posterior a su
  resolución se conserva tal cual. No hay que hacer nada.

## zh-CN

- **由早期版本留下为已清除状态的阈值告警，在升级后的下一次越限时会重新触发。** v1.9 或 v1.10 写入的检查点可能把某条阈值规则记为已触发，而其告警已清除：v1.9 会把一次越限标记在与之前恢复相同的时刻，v1.9 和 v1.10 会把一条早于恢复时间的晚到越限读数计为新的触发。告警保留了恢复状态，但规则认为自己处于触发状态，因此会吞掉之后的越限，直到设备恢复正常。现在 event-processing 从这样的检查点启动时，会把该规则视为已清除，因此下一条越限读数会触发告警。在恢复之后发生的触发保持不变。无需任何操作。
